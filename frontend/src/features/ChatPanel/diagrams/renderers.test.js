import test from 'node:test';
import assert from 'node:assert/strict';
import MarkdownIt from 'markdown-it';
import { diagramFence, registerSvgBlocks, renderDiagram } from './renderers.js';

const md = new MarkdownIt();
registerSvgBlocks(md);
const ordinary = md.renderer.rules.fence;
md.renderer.rules.fence = (tokens, i, options, env, self) =>
  diagramFence(tokens[i], env) ?? ordinary(tokens, i, options, env, self);

function parse(text, streaming = true) {
  const env = { diagrams: [], streaming, lineCount: text.split('\n').length - Number(text.endsWith('\n')) };
  return { html: md.render(text, env), diagrams: env.diagrams };
}

test('hide unfinished diagrams and render on exact fence closure', () => {
  for (const suffix of ['', '\n', '\n<x>', '\n<x>\n', '\n<x>\n```']) {
    const input = '````svg' + suffix;
    const { html, diagrams } = parse(input);
    assert.doesNotMatch(html, /<x>|&lt;x/);
    assert.equal(diagrams[0].state, 'loading');
    assert.equal(parse(input, false).diagrams[0].state, 'incomplete');
    assert.equal(parse(input + '\n````').diagrams[0].state, 'ready');
  }
});

test('preserve mixed, nested and ordinary fences when appending text', () => {
  const text = '> ~~~SVG\n> <svg/>\n> ~~~\n\nhello\n```js\nfoo()\n```\n```mermaid\ngraph TD\n```';
  const { html, diagrams } = parse(text);
  assert.match(html, /language-js/);
  assert.deepEqual(diagrams.map(item => item.source), ['<svg/>\n', 'graph TD\n']);
  assert.ok(diagrams.every(d => d.state === 'ready'));
  assert.deepEqual(parse(text + '\nmore').diagrams, diagrams);
});

test('render consecutive standalone SVGs without exposing their markup', () => {
  const first = '<svg viewBox="0 0 10 10">\n\n<!-- </svg> -->\n<svg><text>$x$</text></svg>\n</svg>';
  const second = '<svg width="8" height="8"/>';
  const { html, diagrams } = parse('图示\n' + first + '\n' + second + '\n说明');
  assert.deepEqual(diagrams, [first, second].map(source => ({ language: 'svg', source, state: 'ready' })));
  assert.doesNotMatch(html, /<svg|&lt;svg/);
  assert.match(html, /说明/);
});

test('wait for the outer SVG to close and report incomplete replies', () => {
  const source = '<svg>\n<svg/>\n<text><![CDATA[</svg>]]></text>';
  assert.equal(parse(source).diagrams[0].state, 'loading');
  assert.equal(parse(source, false).diagrams[0].state, 'incomplete');
  assert.equal(parse(source + '\n</svg>').diagrams[0].state, 'ready');
});

test('preserve drawings when more SVGs or Markdown arrive on the same line', () => {
  const first = '<svg viewBox="0 0 10 10"><rect/></svg>';
  const second = '<svg width="5" height="5"><circle/>';
  const partial = parse(first + ' ' + second);
  assert.deepEqual(partial.diagrams.map(item => item.state), ['ready', 'loading']);
  const finished = parse(first + ' ' + second + '</svg> **说明**\n普通文本', false);
  assert.deepEqual(finished.diagrams.map(item => item.source), [first, second + '</svg>']);
  assert.match(finished.html, /<strong>说明<\/strong>/);
  assert.match(finished.html, /普通文本/);
});

test('keep SVG examples in code and ordinary Markdown as text', () => {
  const text = '`<svg/>`\n\n```xml\n<svg/>\n```\n\n    <svg/>\n\n<svg/> 是一个标签';
  assert.deepEqual(parse(text).diagrams, []);
  assert.match(parse(text).html, /<code>&lt;svg\/?&gt;<\/code>/);
  assert.match(md.render('<svg/>'), /&lt;svg\/&gt;/);
});

test('reject oversized or empty diagrams before loading a renderer', async () => {
  await assert.rejects(renderDiagram('svg', ' '.repeat(10)), /为空/);
  await assert.rejects(renderDiagram('mermaid', 'a'.repeat(200001)), /过长/);
});
