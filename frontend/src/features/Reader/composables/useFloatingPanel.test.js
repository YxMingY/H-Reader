import test from 'node:test';
import assert from 'node:assert/strict';
import { panelRect } from './useFloatingPanel.js';

const rect = { left: 100, top: 100, width: 400, height: 300 };
const viewport = { width: 800, height: 600 };
const min = { width: 300, height: 240 };
const drag = (edge, x, y) => panelRect(rect, edge, x, y, viewport, min);

test('dragging keeps the entire window visible', () => {
  assert.deepEqual(drag('', -500, 600), { ...rect, left: 8, top: 292 });
  assert.deepEqual(drag('', 500, -600), { ...rect, left: 392, top: 8 });
});

test('all eight handles resize only the selected edges', () => {
  for (const edge of ['n','ne','e','se','s','sw','w','nw']) {
    const result = drag(edge, 20, 30);
    assert.equal(result.left, edge.includes('w') ? 120 : 100);
    assert.equal(result.top, edge.includes('n') ? 130 : 100);
    assert.equal(result.left + result.width, edge.includes('e') ? 520 : 500);
    assert.equal(result.top + result.height, edge.includes('s') ? 430 : 400);
  }
});

test('clamped corners keep their opposite corner fixed', () => {
  assert.deepEqual(drag('nw', 900, 800), { left: 200, top: 160, ...min });
  assert.deepEqual(drag('se', 900, 800), { ...rect, width: 692, height: 492 });
  assert.deepEqual(drag('nw', -900, -800), { left: 8, top: 8, width: 492, height: 392 });
});

import { effectScope, nextTick, shallowRef } from 'vue';
import { useFloatingPanel } from './useFloatingPanel.js';

test('released pointers stop resizing, reopening restores only size, and double click resets', async t => {
  const scope = effectScope();
  const saved = new Map();
  t.after(() => scope.stop());
  for (const [name, value] of Object.entries({
    window: { innerWidth: 800, innerHeight: 600, addEventListener() {}, removeEventListener() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    localStorage: { getItem: k => saved.get(k), setItem: (k, v) => saved.set(k,v), removeItem: k => saved.delete(k) },
  })) {
    const old = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { configurable: true, value });
    t.after(() => old ? Object.defineProperty(globalThis, name, old) : delete globalThis[name]);
  }
  const el = shallowRef(null);
  const panel = scope.run(() => useFloatingPanel(el, 'note', () => ({ left: 40, right: 60, top: 30 })));
  const node = { offsetWidth: 400, offsetHeight: 300, getBoundingClientRect: () => rect };
  el.value = node;
  await nextTick();
  const pointer = { pointerId: 1, isPrimary: true, button: 0, clientX: 0, clientY: 0,
    preventDefault() {}, target: { closest: () => null }, currentTarget: { setPointerCapture() {} } };
  panel.start(pointer, 'se');
  const move = { ...pointer, type: 'pointermove', buttons: 1, clientX: 40, clientY: 20 };
  panel.panelEvents.pointermove(move);
  panel.panelEvents.pointermove({ ...move, buttons: 0, clientX: -100 });
  assert.equal(panel.position.value.width, '440px');
  assert.equal(panel.position.value.left, '100px');
  el.value = null;
  await nextTick();
  el.value = node;
  await nextTick();
  assert.equal(panel.position.value.left, '60px');
  assert.equal(panel.position.value.height, '320px');
  panel.reset(pointer);
  assert.equal(saved.size, 0);
  assert.equal(panel.position.value.width, undefined);
  panel.start(pointer, 'se');
  panel.panelEvents.pointermove(move);
  panel.panelEvents.pointerup({ ...pointer, type: 'pointerup' });
  assert.equal(JSON.parse(saved.get('hreader.panel.note')).width, 440);
});
