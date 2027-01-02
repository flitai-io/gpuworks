"""Single-sequence inference for the looped Dory2 checkpoint in Marlin-4B-Dory."""

import math
from types import SimpleNamespace

import torch
import torch.nn.functional as F


class Dory2:
    """Weights and loop modulation are shared; each generation owns its caches."""

    def __init__(self, config, weights, loops=None):
        self.cfg = c = SimpleNamespace(**config)
        if c.model_type != "dory2" or c.hidden_act != "relu2" or not c.loop_input_mixing:
            raise ValueError("Expected the Marlin Dory2 architecture")
        self.w = weights
        self.embed = weights["model.embed_tokens.weight"]
        self.acc = torch.float64 if self.embed.dtype == torch.float64 else torch.float32
        self.start = c.n_input_layers
        self.end = self.start + c.n_recurrent_layers
        self.loops = c.n_recurrent_loops if loops is None else loops
        if not 1 <= self.loops <= c.loop_conditioning_max_loops:
            raise ValueError("Invalid recurrent loop count")
        self.alpha = F.softplus(weights["model.state_update.base_alpha_raw"])
        self.params = {}
        self.seams = []
        for loop in range(self.loops + 1):
            cond = self._condition(loop)
            def project(name):
                return self._linear("model.loop_seam." + name, cond)

            if loop < self.loops:
                self.seams.append((
                    1 + project("entry_gamma"), project("entry_beta"),
                    project("input_mix"), (1 if loop == 0 else 0) + project("exit_gate"),
                ))
                layers = range(self.start, self.end)
            else:
                # The output block uses the terminal loop condition too.
                layers = range(self.end, c.num_hidden_layers)
            for i in layers:
                p = f"model.layers.{i}.loop_conditioning."
                self.params[i, loop] = (
                    1 + self._linear(p + "gamma_head", cond),
                    self._linear(p + "beta_head", cond),
                    self._linear(p + "adapter_gate", cond),
                    1 + self._linear(p + "gate_head", cond),
                )

    def _condition(self, loop):
        c = self.cfg
        half = c.loop_conditioning_hidden_size // 2
        freq = torch.arange(half, dtype=self.acc, device=self.embed.device)
        freq = 100 * torch.exp((-math.log(100) / half) * freq)
        def encode(x):
            angle = freq * x
            return torch.cat((angle.cos(), angle.sin()))
        pos = encode(min(1.0, (loop + 1) / self.loops))
        budget = encode(self.loops / c.loop_conditioning_max_loops)
        emb = torch.cat((pos, budget)).to(self.embed.dtype)
        mid = F.silu(self._linear("model.loop_conditioner.mlp.0", emb))
        return self._linear("model.loop_conditioner.mlp.2", mid)

    def _linear(self, name, x):
        w = self.w[name + ".weight"]
        return F.linear(x.to(w.dtype), w, self.w.get(name + ".bias"))

    def _norm(self, x, name):
        return F.rms_norm(x, (x.shape[-1],), self.w[name + ".weight"], self.cfg.rms_norm_eps)

    def _attention(self, p, x, cache, slot):
        c = self.cfg
        def project(key, heads):
            return self._linear(p + key + "_proj", x).view(len(x), heads, c.head_dim).transpose(0, 1)

        q = project("q", c.num_attention_heads)
        k = project("k", c.num_key_value_heads)
        v = project("v", c.num_key_value_heads)
        mask = None
        if slot in cache:
            old_k, old_v = cache[slot]
            k = torch.cat((old_k, k), dim=1)
            v = torch.cat((old_v, v), dim=1)
            if len(x) > 1:
                mask = torch.ones(len(x), k.size(1), device=x.device, dtype=torch.bool).tril(old_k.size(1))
        cache[slot] = k, v
        copies = c.num_attention_heads // c.num_key_value_heads
        out = F.scaled_dot_product_attention(
            q, k.repeat_interleave(copies, dim=0), v.repeat_interleave(copies, dim=0),
            attn_mask=mask, is_causal=len(x) > 1 and mask is None,
        )
        return self._linear(p + "o_proj", out.transpose(0, 1).reshape(len(x), -1))

    def _delta(self, p, x, cache, slot):
        c = self.cfg
        n, m = len(x), c.linear_num_householder
        kv, vv = c.linear_num_key_heads, c.linear_num_value_heads
        kd, vd = c.linear_key_head_dim, c.linear_value_head_dim
        width = c.linear_conv_kernel_dim
        mixed = torch.cat([self._linear(p + key + "_proj", x) for key in ("v", "k", "q")], -1)
        if slot in cache:
            history, state = cache[slot]
        else:
            history = mixed.new_zeros((width - 1, mixed.size(-1)))
            state = mixed.new_zeros((vv, kd, vd), dtype=self.acc)
        window = torch.cat((history, mixed))
        kernel = self.w[p + "conv1d.weight"].squeeze(1)
        conv = (window.unfold(0, width, 1) * kernel).sum(-1)
        v, k, q = F.silu(conv).to(self.acc).split((m * vv * vd, m * kv * kd, kv * kd), dim=-1)
        def normalize(y):
            return (y * torch.rsqrt(y.square().sum(-1, keepdim=True) + 1e-6)).repeat_interleave(vv // kv, -2)

        v = v.view(n, m, vv, vd)
        k = normalize(k.view(n, m, kv, kd))
        q = normalize(q.view(n, kv, kd)) / math.sqrt(kd)
        a = self._linear(p + "a_proj", x).to(self.acc) + self.w[p + "dt_bias"]
        decay = torch.exp(-self.w[p + "A_log"].to(self.acc).exp() * F.softplus(a))
        beta = self._linear(p + "b_proj", x).to(self.acc).sigmoid().view(n, m, vv, 1, 1)
        out = []
        # Decay once per token, then apply its ordered Householder updates.
        for t in range(n):
            state.mul_(decay[t, :, None, None])
            for j in range(m):
                key = k[t, j, :, None, :]
                error = v[t, j, :, None, :] - torch.bmm(key, state)
                state.addcmul_(key.transpose(1, 2), beta[t, j] * error)
            out.append(torch.bmm(q[t, :, None, :], state))
        cache[slot] = window[n:].clone(), state
        gate = F.silu(self._linear(p + "z_proj", x))
        grouped = (torch.stack(out).view(n, -1) * gate).view(n, kv, -1)
        norm = F.rms_norm(grouped, (grouped.size(-1),), eps=c.rms_norm_eps)
        return self._linear(p + "out_proj", norm.view(n, -1) * self.w[p + "norm.weight"])

    def _block(self, x, layers, loop, cache):
        for i in layers:
            prefix = f"model.layers.{i}."
            z = self._norm(x, prefix + "norm")
            if loop is not None:
                gamma, bias, adapter, gate = self.params[i, loop]
                control = prefix + "loop_conditioning."
                z = gamma * z + bias
                low = self._linear(control + "down_proj", z)
                z = z + self._linear(control + "up_proj", low * adapter)
            mixer = prefix + "mixer."
            kind = self.cfg.layer_types[i]
            if kind == "mlp":
                y = F.relu(self._linear(mixer + "up_proj", z)).square()
                y = self._linear(mixer + "down_proj", y)
            elif kind == "linear_attention":
                y = self._delta(mixer, z, cache, (i, loop))
            elif kind == "full_attention":
                y = self._attention(mixer, z, cache, (i, loop))
            else:
                raise ValueError(f"Unsupported Dory2 layer {kind}")
            x = x + (y if loop is None else gate * y)
        return x

    @torch.inference_mode()
    def forward(self, ids, cache, *, all_logits=False):
        """Consume a prompt chunk or a single new token, keeping independent per-loop state."""
        x = F.embedding(torch.as_tensor(ids, device=self.embed.device, dtype=torch.long), self.embed)
        source = self._block(x, range(self.start), None, cache)
        state = source
        for loop, (gamma, bias, mix, exit_gate) in enumerate(self.seams):
            raw = state + source
            x = raw
            if loop:
                x = gamma * self._norm(raw, "model.loop_seam.entry_norm") + bias + mix * source
            x = self._block(x, range(self.start, self.end), loop, cache)
            step = self._linear("model.state_update.proj", raw).sigmoid() * self.alpha
            updated = state + step * (x - state)
            state = state + exit_gate * (updated - state)
        x = self._block(state, range(self.end, self.cfg.num_hidden_layers), self.loops, cache)
        return self._linear("lm_head", self._norm(x if all_logits else x[-1], "model.norm_f"))
