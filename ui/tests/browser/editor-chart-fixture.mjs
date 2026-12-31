// Load with the Vite fixture so the production editor and chart dependencies
// are resolved together, including CodeMirror's identity-sensitive extensions.
import { createElement } from 'react';
import { createRoot } from 'react-dom/client';
import YamlEditor from '../../src/pages/yamlEditor.tsx';
import CodeViewerEditor from '../../src/pages/inferenceTemplates/codeViewerEditor.tsx';
import { init, use } from 'echarts/core';
import { LineChart } from 'echarts/charts';
import { DataZoomComponent, GridComponent, TooltipComponent, LegendComponent } from 'echarts/components';
import { CanvasRenderer } from 'echarts/renderers';
import { chartOption } from '../../src/theme/chartTheme.ts';
import { colors } from '../../src/theme/tokens.ts';
import { lineOption } from '../../src/pages/analytics/chartOptions.ts';

use([DataZoomComponent, GridComponent, TooltipComponent, LegendComponent, LineChart, CanvasRenderer]);

export function mountEditors() {
  const host = document.createElement('section');
  host.style.backgroundColor = 'var(--surface-floating)';
  document.body.append(host);
  const root = createRoot(host);
  const text = 'models:\n  - id: a\n  - id: b\n';
  root.render(createElement('div', null,
    createElement('div', { id: 'yaml-edit' }, createElement(YamlEditor, {
      value: text, onChange: () => {}, schema: { type: 'object' }, ariaLabel: 'Edit YAML',
    })),
    createElement('div', { id: 'yaml-view' }, createElement(CodeViewerEditor, {
      text, label: 'View YAML', yaml: true, lineNumbers: true, wrap: false,
    })),
  ));
  return () => { root.unmount(); host.remove(); };
}

export function sampleChart(mode, locale) {
  const root = document.createElement('section');
  root.style.backgroundColor = 'var(--surface-floating)';
  document.body.append(root);
  const host = document.createElement('div');
  host.style.height = '200px';
  root.append(host);
  const chart = init(host);
  try {
    const labels = Array.from({ length: 60 }, (_, i) => String(i));
    const option = lineOption({
      labels, valueFormat: String,
      series: [{ name: locale === 'zh' ? '用量' : 'Usage', color: colors.chartPrimary, data: labels.map(Number) }],
    });
    // Show both handle labels without relying on a particular pointer position.
    const slider = option.dataZoom.find(z => z.type === 'slider');
    Object.assign(slider, { handleLabel: { show: true }, labelFormatter: 'slider-{value}', start: 20, end: 80 });
    chart.setOption(chartOption(option, mode));
    const samples = [];
    // Inspect the actual text painted by the canvas renderer, not the option.
    const handles = chart.getZr().storage.getDisplayList(true)
      .filter(el => el.type === 'tspan' && String(el.style.text).startsWith('slider-'));
    if (handles.length !== 2) throw Error('Expected two slider labels, got ' + handles.length);
    for (const el of handles) {
      host.style.color = el.style.fill;
      samples.push([el.style.text, getComputedStyle(host).color, getComputedStyle(root).backgroundColor]);
    }
    return samples;
  } finally {
    chart.dispose();
    root.remove();
  }
}
