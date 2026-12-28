"""Hy4.1-Flash / Hy4-Flash (engine maya-hy4) for the GPUWorks Maya adapter.

Model layout (the Hugging Face repository peasantsmith/Hy4.1-Flash-Maya-GGUF, or a copy
that holds one size):

    <model>/<size>/*-00001-of-00002.gguf[_file]     the trunk (Maya-XS, Maya-XS-8GB, ...)
    <model>/Engram/*-engram-00002-of-00002.gguf_file the n-gram table every size shares
    <model>/Engram/*-engram-scales.bf16             its row scales
    <model>/drafter/*.dfly2                         DFly2.1 drafter   (optional)
    <model>/vision/mmproj-*.gguf                    vision tower      (optional)

The parts may also be mounted apart (a template downloads only the files it needs): each
--part DIR is one more folder that holds some of these subfolders.

The packer and the engine want these side by side in one folder, under the names
upstream's setup gives them (".gguf_file" becomes ".gguf"), so the adapter links them
into a folder of its own; the model mount is only read.

Options (everything else is handed to maya-hy4 unchanged):

  --part DIR               one more folder with parts of the model; repeatable
  --quant SIZE             the size folder; needed when the model holds several
  --max-context N          context tokens per conversation; default 16384
  --parallel N             conversations decoded in turn, 1..8; default 1
  --drafting MODE          auto|on|off|dfly2; default off. auto: the engine measures at its
                           first start whether the drafter pays on this machine
  --vision on|off          default: on when the model has the vision tower
"""
from __future__ import annotations

import hashlib
import json
import shutil
import sys
from pathlib import Path

ENGINE = "maya-hy4"
PACK_TOOL_FILES = ("tools/hy4/pack_gguf.py", "tools/ds4/pack_gguf.py", "tools/strata_tokenizer.py")
PACK_FILES = ("hy4.txt", "tensors.txt", "engram.bin", "tokenizer/vocab.json", "tokenizer/chat_template.jinja")
# tools/maya_quants.py MODEL_DEFAULTS["hy4"]: Tencent's model card
SAMPLING = {"temperature": 0.9, "top_p": 1.0}
REASONING_EFFORT = "high"
DRAFTING = ("auto", "on", "off", "dfly2")
# tools/hy4/download_41.json: the "8gb" layout's plan, for cards under about 10 GB
SMALL_CARD_ARGS = (("--chunk", ["256"]), ("--reserve-gb", ["0.5"]), ("--vram-experts", ["0"]))
# What the engine measures and learns on a machine; kept in the state folder, not in the image
STATE_FILES = {"HY4_Q4X_FILE": "cpu-lane.txt", "HY4_ROUTE_FILE": "prompt-route.txt",
               "HY4_DRAFT_FILE": "drafting.txt", "HY4_HOT_FILE": "expert-hot.bin"}
STAMP = ".gpuworks-pack.json"


class ModelError(ValueError):
    """The model folder or an option does not make a runnable set; the text says why."""


def is_ggml(path: Path) -> bool:
    return path.name.endswith((".gguf", ".gguf_file"))


def local_name(path: Path) -> str:
    return path.name[:-len("_file")] if path.name.endswith(".gguf_file") else path.name


def trunk_of(folder: Path) -> Path | None:
    found = [p for p in sorted(folder.iterdir()) if is_ggml(p) and "-00001-of-00002." in p.name]
    return found[0] if len(found) == 1 else None


def one(folder: Path, pattern: str) -> Path | None:
    found = sorted(folder.glob(pattern)) if folder.is_dir() else []
    if len(found) > 1:
        raise ModelError(f"{folder} holds more than one {pattern}")
    return found[0] if found else None


def part(roots: list[Path], folder: str, pattern: str) -> Path | None:
    found = [f for root in roots if (f := one(root / folder, pattern))]
    if len(found) > 1:
        raise ModelError(f"{folder}/{pattern} is there twice: {found[0]} and {found[1]}")
    return found[0] if found else None


def matches(roots: list[Path]) -> bool:
    """A Hy4 model: size folders beside the shared Engram folder."""
    return any(one(root / "Engram", "Hy4*-engram-scales.bf16") for root in roots)


class Hy4Layout:
    def __init__(self, roots: list[Path], quant: str = ""):
        for root in roots:
            if not root.is_dir():
                raise ModelError(f"the model folder {root} does not exist")
        model = ", ".join(str(r) for r in roots)
        sizes = {p.name: t for root in roots for p in sorted(root.iterdir())
                 if p.is_dir() and p.name.startswith("Maya-") and (t := trunk_of(p))}
        if quant and quant not in sizes:
            raise ModelError(f"--quant {quant}: no trunk for it in {model} (found: {', '.join(sizes) or 'none'})")
        if not quant and len(sizes) != 1:
            raise ModelError(f"{model} holds {len(sizes)} sizes ({', '.join(sizes) or 'none'}); name one with --quant")
        self.quant = quant or next(iter(sizes))
        self.trunk = sizes[self.quant]
        self.engram = part(roots, "Engram", "*-engram-00002-of-00002.gguf*")
        self.scales = part(roots, "Engram", "*-engram-scales.bf16")
        if not self.engram or not self.scales:
            raise ModelError(f"Engram/ in {model} needs the n-gram table (*.gguf_file) and its scales (*.bf16)")
        self.drafter = part(roots, "drafter", "*.dfly2")
        self.vision = part(roots, "vision", "mmproj-*.gguf")

    @property
    def small_card(self) -> bool:
        return self.quant.endswith("-8GB")

    def links(self) -> dict[str, Path]:
        """Name in the linked folder -> file. The table takes its trunk's name, as shard 2 of the same set."""
        trunk = local_name(self.trunk)
        out = {trunk: self.trunk, trunk.replace("-00001-of-", "-00002-of-"): self.engram, self.scales.name: self.scales}
        for part in (self.drafter, self.vision):
            if part:
                out[part.name] = part
        return out


def signature(layout: Hy4Layout, root: Path) -> dict:
    tools = hashlib.sha256()
    for rel in PACK_TOOL_FILES:
        tools.update(rel.encode())
        if (root / rel).is_file():
            tools.update((root / rel).read_bytes())
    files = {name: [str(f), f.stat().st_size, f.stat().st_mtime_ns] for name, f in layout.links().items()}
    return {"files": files, "tools": tools.hexdigest()}


def ensure_pack(layout: Hy4Layout, base: Path, root: Path, run) -> Path:
    """The linked model folder and the engine's index of it; built again when a file or the tool changed."""
    folder = base / f"Hy4.1-Flash-{layout.quant}"
    pack = folder / ENGINE
    sig = signature(layout, root)
    try:
        have = json.loads((pack / STAMP).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        have = None
    if have == sig and all((pack / f).exists() for f in PACK_FILES):
        return pack
    if folder.exists():
        shutil.rmtree(folder)          # links and the index only; rmtree does not follow links
    folder.mkdir(parents=True)
    links = layout.links()
    for name, target in links.items():
        (folder / name).symlink_to(target.resolve())
    shards = [n for n in links if n.endswith(".gguf") and "-of-00002" in n]
    cmd = [sys.executable, str(root / PACK_TOOL_FILES[0]), "--model", str(folder), "--out", str(pack),
           "--mmproj", layout.vision.name if layout.vision else "none", "--mtp", "none",
           "--drafter", layout.drafter.name if layout.drafter else "none", "--files", *shards]
    done = run(cmd, cwd=str(root))
    missing = [f for f in PACK_FILES if not (pack / f).exists()]
    if done.returncode != 0 or missing:
        raise ModelError(f"the pack builder failed (exit {done.returncode}, missing: {', '.join(missing) or 'none'})")
    (pack / STAMP).write_text(json.dumps(sig, indent=1), encoding="utf-8")
    return pack


def engine_groups(layout: Hy4Layout, pack: Path, context: int, parallel: int, drafting: str, vision: bool | None,
                  cpu_threads: int | None) -> list[tuple[str, list[str]]]:
    """maya-hy4's arguments as upstream's setup writes them. It stops at a flag it does not know."""
    if drafting not in DRAFTING:
        raise ModelError(f"--drafting takes {', '.join(DRAFTING)}, not {drafting!r}")
    if vision and not layout.vision:
        raise ModelError("--vision on, but the model has no vision/mmproj-*.gguf")
    groups = [("--pack", [str(pack)]), ("--max-context", [str(context)])]
    if layout.small_card:
        groups += [(f, list(v)) for f, v in SMALL_CARD_ARGS]
    groups.append(("--drafting", [drafting if layout.drafter else "off"]))
    if layout.vision and vision is False:
        groups.append(("--vision", ["off"]))
    groups.append(("--parallel", [str(parallel)]))
    if cpu_threads:
        groups.append(("--cpu-threads", [str(cpu_threads)]))
    return groups


def state_env(base: Path, quant: str) -> dict[str, str]:
    return {key: str(base / f"{quant}-{name}") for key, name in STATE_FILES.items()}
