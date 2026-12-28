import assert from 'node:assert/strict';
import test from 'node:test';
import { JSDOM } from 'jsdom';
import { validateSvg } from './svg.js';
import { svgPreview } from './svgPreview.js';

const { DOMParser, XMLSerializer } = new JSDOM().window;
Object.assign(globalThis, { DOMParser, XMLSerializer });
const open = '<svg viewBox="0 0 320 120">';
const diagram = body => open + body + '</svg>';

test('repair omitted namespaces and infer dimensions without editing source', () => {
  const input = '<svg width="320px" height="120"><defs><circle id="点" r="3"/></defs><use xlink:href="#点"/></svg>';
  const result = validateSvg(input);
  assert.match(result.svg, /xmlns="http:\/\/www.w3.org\/2000\/svg"/);
  assert.match(result.svg, /viewBox="0 0 320 120"/);
  assert.match(result.svg, /xlink:href="#点"/);
  assert.equal(result.width, 2400);
  assert.equal(result.height, 900);
  assert.throws(() => validateSvg('<svg width="100%" height="100%"/>'), /宽高/);
  assert.throws(() => validateSvg('<svg xmlns="urn:other" viewBox="0 0 1 1"/>'), /格式/);
});

test('local gradients, styles, shadows and text survive, decorative filters and links degrade', () => {
  const { svg } = validateSvg(diagram(`
    <style>/* theme */ .a { fill: url("#paint"); filter:url(#shadow) }</style>
    <defs><linearGradient id="paint"/><filter id="shadow"><feDropShadow stdDeviation="2"/></filter>
    <filter id="skip"><feTurbulence/></filter></defs>
    <a href="https://example.invalid"><text class="a" aria-label="user@example.org">click href https://example.org</text></a>`));
  assert.match(svg, /feDropShadow/);
  assert.match(svg, /click href https:\/\/example.org/);
  assert.doesNotMatch(svg, /example.invalid|feTurbulence|id="skip"/);
});

test('reject script, event, remote resources, XML entities and malformed inputs', () => {
  for (const body of ['<script/>', '<foreignObject/>', '<rect onload="x"/>', '<image href="a"/>',
    '<use href="https://example.invalid"/>', '<use href="javascript:alert(1)"/>',
    '<g xml:base="https://example.invalid"/>', '<path fill="url(//example.invalid)"/>',
    '<style>@import "https://example.invalid";</style>', '<style>.x{fill:u/**/rl(remote)}</style>',
    '<style>.x{fill:u\\72 l(remote)}</style>', '<style>.x{fill:url(&#104;ttps://example.invalid)}</style>',
    '<rect>']) {
    assert.throws(() => validateSvg(diagram(body)), undefined, body);
  }
  assert.throws(() => validateSvg('<!DOCTYPE svg>' + diagram('')), /XML/);
  assert.throws(() => validateSvg(diagram('<g/>'.repeat(6000))), /复杂/);
});

test('preview only complete drawing elements within open groups', () => {
  const start = open + '<defs><circle id="pt" r="1"/></defs><g transform="translate(10)">';
  const first = start + '<rect width="10" height="5" aria-label="x > 1"/>';
  assert.equal(svgPreview(start), '');
  for (const tail of ['', '<path d="M1', '<text>abc', '<!-- <circle/>', '<text><![CDATA[<path/>', '<g><circle']) {
    assert.equal(svgPreview(first + tail), first + '</g></svg>');
  }
  const next = first + '<text>名称</text><g><use href="#pt"/>';
  assert.equal(svgPreview(next), next + '</g></g></svg>');
  assert.doesNotThrow(() => validateSvg(svgPreview(next)));
  assert.throws(() => validateSvg(svgPreview(first + '<rect onclick="x"/>')), /事件/);
  assert.equal(svgPreview(open + '<path d="' + 'a'.repeat(200000)), '');
});
