import { createI18n, dom } from './helpers/dom.ts';
import React from 'react';
import assert from 'node:assert/strict';
import { afterEach, test } from 'node:test';
import { I18nextProvider } from 'react-i18next';
import { STREAM_INTERRUPTED_ERROR } from '../src/pages/playground/api';
import { ABORTED_ERROR } from '../src/pages/playground/conversations/streams';

const { render, screen, cleanup, waitFor } = await import('@testing-library/react');
const userEvent = (await import('@testing-library/user-event')).default;
const { default: MessageBubble } = await import('../src/pages/playground/MessageBubble.tsx');
afterEach(cleanup);

for (const lng of ['en', 'zh'] as const) {
  test(`unexpected stream EOF uses localized error and retains partial text (${lng})`, async () => {
    const { i18n, locale } = await createI18n(['playground'], lng);
    render(<I18nextProvider i18n={i18n}><MessageBubble message={{ id: 'partial', role: 'assistant',
      content: 'partial answer', streaming: false, error: STREAM_INTERRUPTED_ERROR }} /></I18nextProvider>);
    assert.ok(screen.getByText('partial answer'));
    assert.equal(screen.getByRole('alert').textContent, locale.playground.pane.streamInterrupted);
    assert.equal(document.body.textContent?.includes(STREAM_INTERRUPTED_ERROR), false);
    assert.equal(document.body.textContent?.includes(locale.playground.pane.generationStopped), false);
    assert.equal(document.body.textContent?.includes(locale.playground.pane.interrupted), false);
  });
  test(`user abort keeps its distinct localized status (${lng})`, async () => {
    const { i18n, locale } = await createI18n(['playground'], lng);
    render(<I18nextProvider i18n={i18n}><MessageBubble message={{ id: 'stopped', role: 'assistant',
      content: 'partial answer', streaming: false, error: ABORTED_ERROR }} /></I18nextProvider>);
    assert.equal(screen.getByRole('alert').textContent, locale.playground.pane.generationStopped);
    assert.equal(document.body.textContent?.includes(locale.playground.pane.streamInterrupted), false);
  });
}

// A reply kept without metrics (cut off by a reload, or saved by an older
// version) still closes with its copy action under the text; an empty one
// has nothing to copy and no row.
test('a reply without metrics still ends with its copy action', async () => {
  const { i18n, locale } = await createI18n(['playground'], 'en');
  const { rerender } = render(<I18nextProvider i18n={i18n}><MessageBubble message={{ id: 'kept', role: 'assistant',
    content: 'partial answer', streaming: false, interrupted: true }} /></I18nextProvider>);
  const copy = screen.getByRole('button', { name: locale.playground.pane.copyReply });
  assert.ok(document.querySelector('.playground-metrics')?.contains(copy));
  assert.equal(document.querySelector('.playground-message-meta button'), null);
  rerender(<I18nextProvider i18n={i18n}><MessageBubble message={{ id: 'empty', role: 'assistant',
    content: '', streaming: false, interrupted: true }} /></I18nextProvider>);
  assert.equal(document.querySelector('.playground-metrics'), null);
});

test('streaming state, attachments, reasoning keyboard toggle, notices and metric tooltips work as before', async () => {
  const { i18n, locale } = await createI18n(['playground'], 'en');
  const user = userEvent.setup({ document: dom.window.document });

  // User message with image and audio attachments renders both badges without assistant chrome.
  const { rerender } = render(
    <I18nextProvider i18n={i18n}>
      <MessageBubble message={{
        id: 'u1',
        role: 'user',
        content: 'Describe these',
        attachments: [
          { id: 'img-1', name: 'chart.png', type: 'image', dataURL: 'data:image/png;base64,AA==' },
          { id: 'aud-1', name: 'clip.wav', type: 'audio', dataURL: 'data:audio/wav;base64,AA==' },
        ],
      }} />
    </I18nextProvider>,
  );
  assert.ok(screen.getByText(`${locale.playground.pane.image} · chart.png`));
  assert.ok(screen.getByText(`${locale.playground.pane.audio} · clip.wav`));
  assert.equal(document.querySelector('.playground-message-meta'), null);

  // Assistant streaming empty content shows spinner and cursor, no copy button.
  rerender(
    <I18nextProvider i18n={i18n}>
      <MessageBubble message={{ id: 'a1', role: 'assistant', model: 'qwen', content: '', streaming: true }} />
    </I18nextProvider>,
  );
  assert.equal(document.querySelector('.playground-message-meta strong')?.textContent, 'qwen');
  assert.ok(screen.getByRole('status', { name: locale.playground.conversations.generating }));
  assert.ok(document.querySelector('.playground-stream-cursor'));
  assert.equal(screen.queryByRole('button', { name: locale.playground.pane.copyReply }), null);

  // Completed reply with reasoning, truncated notice, metrics, cache hit and tooltip.
  rerender(
    <I18nextProvider i18n={i18n}>
      <MessageBubble message={{
        id: 'a1',
        role: 'assistant',
        model: 'qwen',
        reasoning: 'Step 1',
        content: 'Final answer',
        streaming: false,
        truncated: true,
        usage: { prompt_tokens: 100, completion_tokens: 20, prompt_tokens_details: { cached_tokens: 50 } },
        metrics: { durationMS: 1200, ttftMS: 150, tpotMS: 50, tps: 20, prefillTPS: 400, outputTokens: 20, approximate: true },
      }} />
    </I18nextProvider>,
  );
  assert.equal(screen.queryByRole('status', { name: locale.playground.conversations.generating }), null);
  assert.ok(screen.getByText(locale.playground.pane.truncated));
  assert.ok(screen.getByText('50 (50%)'));
  assert.ok(screen.getByText('≈20'));

  const reasoningToggle = screen.getByRole('button', { name: new RegExp(locale.playground.pane.reasoning) });
  assert.equal(reasoningToggle.getAttribute('aria-expanded'), 'true');
  reasoningToggle.focus();
  await user.keyboard('{Enter}');
  assert.equal(reasoningToggle.getAttribute('aria-expanded'), 'false');
  await user.keyboard(' ');
  await waitFor(() => assert.equal(reasoningToggle.getAttribute('aria-expanded'), 'true'));

  await user.hover(screen.getByText('TTFT').closest('span')!);
  assert.equal((await screen.findByRole('tooltip')).textContent, locale.playground.metrics.ttft);
});
