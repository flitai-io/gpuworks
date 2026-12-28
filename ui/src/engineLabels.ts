/**
 * Human-readable engine names used by deployment controls.
 *
 * The engine name is also the wire/API identity. Keep it visible in option
 * labels so custom engines cannot silently collapse into the SGLang label.
 */
const knownEngines: Record<string, { name: string; logo?: string }> = {
  vllm: { name: "vLLM", logo: "/assets/engine-logos/vllm.svg" },
  sglang: { name: "SGLang", logo: "/assets/engine-logos/sglang.svg" },
  callable: { name: "Callable" },
};

function engineBrand(name: string) {
  const key = name.trim().toLowerCase();
  return Object.hasOwn(knownEngines, key) ? knownEngines[key] : undefined;
}

export function engineDisplayName(name: string): string {
  return engineBrand(name)?.name ?? name;
}

export function engineLogo(name: string) {
  return engineBrand(name)?.logo;
}

export function engineOptionLabel(name: string): string {
  const brand = engineBrand(name);
  // Keep the canonical ID visible even for built-in engines. This is what
  // distinguishes similarly branded adapters (for example sglang/callable)
  // and makes the value easy to match with server logs and API payloads.
  return brand ? `${brand.name} · ${name}` : name;
}
