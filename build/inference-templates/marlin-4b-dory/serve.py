"""Serve the fast K=2, text-only format used by Marlin-4B-Dory."""

import hashlib
import json

import torch
from jinja2.sandbox import ImmutableSandboxedEnvironment
from safetensors.torch import load_file
from tokenizers import Tokenizer

from dory2 import Dory2
from single_chat import serve


def choose(logits, temperature, top_p):
    if temperature == 0:
        return int(logits.argmax().item())
    probabilities = torch.softmax(logits.float() / temperature, dim=-1)
    if top_p < 1:
        ordered, indices = probabilities.sort(descending=True)
        ordered.masked_fill_(ordered.cumsum(0) - ordered >= top_p, 0)
        return int(indices[torch.multinomial(ordered, 1)].item())
    return int(torch.multinomial(probabilities, 1).item())


class Marlin:
    context = 4096

    def __init__(self, root):
        template = (root / "chat_template.jinja").read_bytes()
        if hashlib.sha256(template).hexdigest() != "82753bef5cedc4932c1ed509b5c9a12be680fd86d1adb65bc3f7398d11c8eebc":
            raise RuntimeError("Restore the pinned Marlin chat template")
        env = ImmutableSandboxedEnvironment(trim_blocks=True, lstrip_blocks=True)
        self.template = env.from_string(template.decode())
        self.tokenizer = Tokenizer.from_file(str(root / "tokenizer.json"))
        config = json.loads((root / "config.json").read_text())
        generation = json.loads((root / "generation_config.json").read_text())
        self.stop_ids = set(generation["eos_token_id"])
        weights = load_file(str(root / "model.safetensors"), device="cuda")
        self.net = Dory2(config, weights, loops=2)

    def prompt(self, chat):
        messages = []
        for msg in chat.messages:
            text = msg.content
            if isinstance(text, list):
                if not all(p.get("type") == "text" and isinstance(p.get("text"), str) for p in text):
                    raise ValueError("Marlin-4B-Dory only accepts text")
                text = "\n".join(p["text"] for p in text)
            messages.append({"role": msg.role, "content": text})
        rendered = self.template.render(messages=messages, add_generation_prompt=True, enable_thinking=False)
        ids = self.tokenizer.encode(rendered, add_special_tokens=False).ids
        if len(ids) + chat.limit > self.context:
            raise ValueError("Prompt and output exceed 4096 tokens")
        return ids

    def generate(self, chat, cancelled):
        ids = self.prompt(chat)
        yield len(ids)
        cache = {}
        with torch.inference_mode():
            for start in range(0, len(ids), 128):
                if cancelled.is_set():
                    return
                logits = self.net.forward(ids[start:start + 128], cache)
            generated = []
            sent = ""
            for _ in range(chat.limit):
                if cancelled.is_set():
                    return
                token = choose(logits, chat.temperature, chat.top_p)
                done = token in self.stop_ids
                if not done:
                    generated.append(token)
                text = self.tokenizer.decode(generated, skip_special_tokens=True)
                if not done and len(generated) < chat.limit:
                    text = text.rstrip("\ufffd")
                yield text[len(sent):], done
                sent = text
                if done or len(generated) >= chat.limit:
                    return
                logits = self.net.forward([token], cache)


if __name__ == "__main__":
    serve(Marlin)
