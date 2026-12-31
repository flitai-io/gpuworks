// Loaded by the Node runner and through Vite in the browser. Measure the
// actual caption over its SVG block, not the HTML ancestor behind the SVG.
export async function checkTrack(page) {
  await page.evaluate(async () => {
    const { measure } = await import('/tests/browser/track-contrast.mjs');
    await measure();
  });
}

export async function measure() {
  const [React, { createRoot }, { flushSync }, { CardTrack }, { default: VendorLogo }, { setVendorDictionary, vendorDictionary }, { SEGMENT_STYLE }] = await Promise.all([
    import('react'), import('react-dom/client'), import('react-dom'),
    import('../../src/pages/scheduling/TimelineLanes.tsx'), import('../../src/components/VendorLogo.tsx'),
    import('../../src/vendors.ts'), import('../../src/pages/monitor/RequestRow.tsx'),
    import('../../src/pages/scheduling/scheduling.css'), import('../../src/pages/scheduling/nodeReview.css'),
  ]);
  const host = document.createElement('section');
  host.className = 'node-review';
  host.style.cssText = 'width:480px;background:var(--surface-floating)';
  document.body.append(host);
  const root = createRoot(host);
  const original = vendorDictionary();
  const ctx = document.createElement('canvas').getContext('2d');
  function rgb(...layers) {
    ctx.clearRect(0, 0, 1, 1);
    for (const [color, alpha = 1] of layers) {
      ctx.globalAlpha = alpha;
      ctx.fillStyle = color;
      ctx.fillRect(0, 0, 1, 1);
    }
    const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
    if (a !== 255) throw new Error('Unresolved track surface');
    return [r, g, b];
  }
  function contrast(name, foreground, background, minimum) {
    const light = channels => channels.map(n => n / 255).map(v => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4)
      .reduce((sum, v, i) => sum + v * [.2126, .7152, .0722][i], .05);
    const a = light(foreground), b = light(background);
    const ratio = Math.max(a, b) / Math.min(a, b);
    if (!(ratio >= minimum)) throw new Error(name + ' contrast ' + ratio + ' < ' + minimum);
  }
  try {
    setVendorDictionary([{ id: 'iluvatar', brand: 'Iluvatar', frameworks: [], features: [], runtimes: [] }]);
    const h = React.createElement;
    const span = { fromMs: 0, toMs: 60000 };
    // Include the reported yellow and the nearest hues to HSL's luminance extrema.
    const tracks = [3, 24, 329].map(id => h(CardTrack, { key: id, span, ticks: [{ x: 500 }],
      gpu: { index: id, segments: [{ deployment_id: id, deployment: 'GPU', instance: 'A', state: 'awake',
        from: new Date(span.fromMs).toISOString(), to: new Date(span.toMs).toISOString() }] } }));
    flushSync(() => root.render(h('div', null, ...tracks, h(VendorLogo, { vendor: 'iluvatar' }), h(VendorLogo, { vendor: 'unknown' }),
      ...['gateway', 'tail'].map(phase => h('span', { key: phase, className: phase, style: { background: SEGMENT_STYLE[phase] } })))));
    const surface = getComputedStyle(host).backgroundColor;
    const lanes = host.querySelectorAll('.timeline-track');
    if (lanes.length !== tracks.length) throw new Error('Timeline tracks missing');
    for (const track of lanes) {
      const label = track.querySelector('.track-caption span');
      if (!label?.offsetWidth) throw new Error('Timeline caption missing');
      const fill = getComputedStyle(track.querySelector('rect[data-state=awake]')).fill;
      contrast('timeline ' + fill, rgb([getComputedStyle(label).color]), rgb([fill]), 4.5);
    }
    for (const phase of ['gateway', 'tail']) {
      const fill = getComputedStyle(host.querySelector('.' + phase)).backgroundColor;
      contrast(phase, rgb([surface], [fill]), rgb([surface]), 3);
    }
    for (const vendor of ['iluvatar', 'unknown']) {
      const svg = host.querySelector('.vendor-logo-' + vendor + ' svg');
      const plate = getComputedStyle(svg.querySelector('circle'));
      const behind = rgb([surface], [plate.fill, Number(plate.opacity)]);
      contrast(vendor + ' ring', rgb([getComputedStyle(svg.querySelector('path')).stroke]), behind, 3);
      contrast(vendor + ' letter', rgb([getComputedStyle(svg.querySelector('text')).fill]), behind, 4.5);
    }
  } finally {
    root.unmount();
    setVendorDictionary(original);
    host.remove();
  }
}
