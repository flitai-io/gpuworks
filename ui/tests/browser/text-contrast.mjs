// Only take a second, text-free screenshot when a gradient needs sampling.
// Keep currentColor intact so the background itself does not change.
export async function textContrast(page, scope = "body") {
  const result = await page.evaluate(scan, { scope });
  if (!result.images.length) return result;
  const png = await page.screenshot({
    scale: "css",
    style: "*, *::placeholder { -webkit-text-fill-color: transparent !important; text-shadow: none !important; }",
  });
  return page.evaluate(scan, { scope, background: "data:image/png;base64," + png.toString("base64") });
}

async function scan({ scope, background }) {
  let pixels;
  if (background) {
    const image = new Image();
    image.src = background;
    await image.decode();
    const canvas = document.createElement("canvas");
    canvas.width = image.width;
    canvas.height = image.height;
    const context = canvas.getContext("2d");
    context.drawImage(image, 0, 0);
    pixels = context.getImageData(0, 0, canvas.width, canvas.height);
  }
  const ctx = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  const cache = new Map();
  function rgba(value) {
    if (!cache.has(value)) {
      ctx.clearRect(0, 0, 1, 1);
      ctx.fillStyle = value;
      ctx.fillRect(0, 0, 1, 1);
      const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
      cache.set(value, [r, g, b, a / 255]);
    }
    return cache.get(value);
  }
  function over(top, bottom, opacity) {
    const back = bottom[3] * (1 - top[3]), alpha = top[3] + back;
    return [...[0, 1, 2].map(i => (top[i] * top[3] + bottom[i] * back) / (alpha || 1)), alpha * opacity];
  }
  const luminance = rgb => rgb.slice(0, 3).map(v => v / 255)
    .map(v => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4)
    .reduce((sum, v, i) => sum + v * [.2126, .7152, .0722][i], 0);
  const findings = new Map();
  let checked = 0;
  const images = new Set();
  function check(el, placeholder) {
    // Inactive controls and visually hidden accessibility labels are not visible active text.
    if (el.closest(":disabled,[aria-disabled=true],.sr-only") || !el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) return;
    // A sibling SVG paints the caption background. checkTrack measures
    // that actual rectangle and its label in the semantic browser fixture.
    if (el.matches(".timeline-track > .track-caption > span")) return;
    const style = getComputedStyle(el, placeholder ? "::placeholder" : null);
    const color = el.matches("svg text,svg tspan") ? style.fill : style.color;
    if (color === "none" || !parseFloat(style.fontSize)) return;
    let ink = [...rgba(color)], paper = [0, 0, 0, 0];
    if (placeholder) ink[3] *= Number(style.opacity);
    if (!ink[3]) return;
    const large = parseFloat(style.fontSize) >= (Number(style.fontWeight) >= 700 ? 56 / 3 : 24);
    const limit = large ? 3 : 4.5;
    const element = [el.parentElement, el].map(n => n.localName + "." + [...n.classList].slice(0, 4).join(".")).join(" > ") + (placeholder ? "::placeholder" : "");
    function report(detail) {
      findings.set(element + detail, { rule: "text-contrast", element, detail });
    }
    function ratioOn(foreground, surface) {
      const [a, b] = [foreground, surface].map(luminance).sort((x, y) => y - x);
      return (a + .05) / (b + .05);
    }
    function sample(layer) {
      images.add(layer.localName + "." + [...layer.classList].slice(0, 2).join("."));
      if (!pixels) return;
      if (getComputedStyle(layer).backgroundImage.includes("url(") || el.matches("svg *,input,textarea")) {
        return report("image background needs a rendered fixture");
      }
      const foreground = [...rgba(color)];
      for (let parent = el; parent; parent = parent.parentElement) foreground[3] *= Number(getComputedStyle(parent).opacity);
      let worst = Infinity;
      for (const child of el.childNodes) {
        if (child.nodeType !== Node.TEXT_NODE || !child.data.trim()) continue;
        const range = document.createRange();
        range.selectNodeContents(child);
        for (const rect of range.getClientRects()) {
          for (let y = Math.max(0, Math.ceil(rect.top)); y < Math.min(pixels.height, rect.bottom); y++) {
            for (let x = Math.max(0, Math.ceil(rect.left)); x < Math.min(pixels.width, rect.right); x++) {
              const i = 4 * (y * pixels.width + x);
              const surface = [pixels.data[i], pixels.data[i + 1], pixels.data[i + 2], 1];
              worst = Math.min(worst, ratioOn(over(foreground, surface, 1), surface));
            }
          }
        }
      }
      if (!Number.isFinite(worst)) return report("no gradient pixels under text");
      checked++;
      if (worst < limit) report(color + " on gradient = " + worst.toFixed(3) + " < " + limit);
    }
    const layers = [];
    for (let node = el; node; node = node.parentElement) {
      layers.push(node);
      const sibling = node.previousElementSibling;
      if (node.matches("[data-slot=button-content]") && sibling?.matches("[data-slot=button-background]") &&
          sibling.checkVisibility({ checkVisibilityCSS: true })) layers.push(sibling);
    }
    for (const node of layers) {
      const s = getComputedStyle(node);
      let bg = rgba(s.backgroundColor);
      if (s.backgroundImage !== "none" && paper[3] < 1) {
        // Pinned table cells layer uniform gradients over an opaque surface.
        const layers = s.backgroundImage.split(/, (?=linear-gradient\()/);
        for (const layer of layers.reverse()) {
          const match = /^linear-gradient\((.+), \1\)$/.exec(layer);
          if (!match) return sample(node);
          bg = over(rgba(match[1]), bg, 1);
        }
      }
      const isSibling = node.matches("[data-slot=button-background]");
      if (isSibling) bg = [...bg.slice(0, 3), bg[3] * Number(s.opacity)];
      const opacity = isSibling ? 1 : Number(s.opacity);
      ink = over(ink, bg, opacity);
      paper = over(paper, bg, opacity);
    }
    const white = [255, 255, 255, 1];
    const ratio = ratioOn(over(ink, white, 1), over(paper, white, 1));
    checked++;
    if (ratio >= limit) return;
    const detail = color + " on " + paper.slice(0, 3).map(Math.round) + " = " + ratio.toFixed(3) + " < " + limit;
    report(detail);
  }
  for (const el of document.querySelector(scope).querySelectorAll("*")) {
    if (el.matches("input,textarea")) {
      if (el.value || el.matches(":placeholder-shown")) check(el, !el.value);
    } else if ([...el.childNodes].some(n => n.nodeType === Node.TEXT_NODE && n.data.trim())) check(el, false);
  }
  return { checked, images: [...images], findings: [...findings.values()] };
}
