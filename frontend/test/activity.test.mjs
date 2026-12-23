import assert from 'node:assert/strict';
import test from 'node:test';

// The renderer registers listeners at import time. Only use the HTML and
// summary helpers here, without mounting the app or parsing Markdown.
globalThis.window = { fetch, marked: { use() {} } };
globalThis.document = { getElementById() {}, addEventListener() {} };
globalThis.customElements = { define() {} };
globalThis.HTMLElement = class {};
Object.defineProperty(globalThis, 'localStorage', { value: { getItem() { return null; } } });

const { summarizeActivity, reviewRefs, searchSnippet } = await import('../../internal/web/static/conversation.js');
const { renderToolPart } = await import('../../internal/web/static/render.js');
const { setCurrentDetailId } = await import('../../internal/web/static/state.js');

const tool = (toolName, failed = false) => ({ type: 'tool', toolName, failed, content: 'result' });

test('Kimi failures are a subset of calls, with all details initially closed', () => {
  const parts = [
    ...Array.from({length: 7}, () => tool('Read')),
    ...Array.from({length: 7}, () => tool('Grep')),
    ...Array.from({length: 27}, (_, i) => tool('Bash', i < 8)),
    { type: 'text', content: 'Answer' },
  ];
  const { label, failed } = summarizeActivity(parts);
  assert.equal(label, '7 reads · 7 searches · 27 commands');
  assert.equal(failed, 8);
  for (const part of [...parts.slice(0, -1), tool('Edit'), tool('Write')]) {
    assert.match(renderToolPart(part), /^<details class="tool-details( failed)?">/);
  }
});

test('live errors replace pending calls without opening the output', () => {
  const pending = { ...tool('exec_command'), content: '' };
  assert.equal(summarizeActivity([pending], '', true).label, '1 running');
  const result = { ...pending, failed: true };
  assert.equal(summarizeActivity([result], '', true).failed, 1);
  assert.match(renderToolPart(result, true), /^<details class="tool-details failed">/);
});

test('only inline images are omitted from the tool summary', () => {
  const image = { ...tool('mcp__srcode__show_image'), toolTarget: 'plot.png' };
  assert.equal(summarizeActivity([image]).label, '1 tool call');
  setCurrentDetailId('session');
  assert.equal(summarizeActivity([image]).label, '');
  assert.match(renderToolPart(image), /class="tool-image"/);
  const error = { ...image, failed: true };
  assert.equal(summarizeActivity([error]).failed, 1);
  assert.match(renderToolPart(error), /^<details class="tool-details failed">/);
});

test('search snippets show the match in long code and normalize whitespace', () => {
  assert.equal(searchSnippet('hello\n   WORLD', 'Hello World'), 'hello WORLD');
  assert.equal(searchSnippet('a'.repeat(200) + '蓝鲸', '蓝鲸'), '…' + 'a'.repeat(30) + '蓝鲸');
  assert.equal(searchSnippet('example', 'missing'), '');
  assert.equal(searchSnippet('example', ' '), '');
});

test('review labels respect old and new coordinates and reset between excerpts', () => {
  const patch = '--- a\r\n+++ b\r\n@@ -10,2 +30,2 @@\r\n context\r\n-old\r\n+new\r\n@@ -2 +5 @@\n+next\n@@ Replacement @@\n-before\n+after';
  assert.deepEqual(reviewRefs(patch), ['', '', '', '', 'old line 11', 'new line 31', '', 'new line 5', '', 'removed', 'added']);
});
