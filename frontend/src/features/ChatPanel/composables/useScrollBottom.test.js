import assert from 'node:assert/strict';
import test from 'node:test';
import { useScrollBottom } from './useScrollBottom.js';

function setup(t) {
  const frames = [];
  const originalFrame = globalThis.requestAnimationFrame;
  globalThis.requestAnimationFrame = callback => frames.push(callback);
  t.after(() => { globalThis.requestAnimationFrame = originalFrame; });
  const viewport = {
    clientHeight: 200,
    scrollHeight: 500,
    get scrollTop() { return this.position; },
    set scrollTop(value) { this.position = Math.min(value, this.scrollHeight - this.clientHeight); },
    position: 0,
  };
  const follow = useScrollBottom();
  const scroll = (position) => {
    viewport.scrollTop = position;
    follow.handleScroll({ currentTarget: viewport });
  };
  const flushFrames = () => {
    while (frames.length) frames.shift()();
  };
  return { viewport, follow, scroll, flushFrames, frames };
}

test('late layout changes follow the bottom without another stream chunk', async (t) => {
  const { viewport, follow, scroll, flushFrames } = setup(t);
  const content = {};
  const observed = new Set();
  let resize;
  const original = globalThis.ResizeObserver;
  globalThis.ResizeObserver = class {
    constructor(callback) { resize = callback; }
    observe(element) { observed.add(element); }
    disconnect() { observed.clear(); }
  };
  t.after(() => { globalThis.ResizeObserver = original; });
  const disconnect = follow.observeSize(viewport, content);
  assert.deepEqual(observed, new Set([viewport, content]));

  viewport.clientHeight = 600;
  viewport.scrollHeight = 1000;
  await follow.scrollToBottom(viewport);
  flushFrames();
  assert.equal(viewport.scrollTop, 400);
  viewport.scrollHeight = 1072;
  scroll(400);
  assert.equal(follow.userScrolledAway.value, false);
  resize();
  assert.equal(viewport.scrollTop, 472);

  viewport.clientHeight = 500;
  resize();
  assert.equal(viewport.scrollTop, 572);
  viewport.scrollHeight = 1000;
  scroll(500);
  resize();
  assert.equal(follow.userScrolledAway.value, false);
  scroll(499);
  viewport.scrollHeight += 100;
  resize();
  assert.equal(viewport.scrollTop, 499);
  scroll(598);
  viewport.scrollHeight += 100;
  resize();
  assert.equal(viewport.scrollTop, 700);
  disconnect();
  assert.equal(observed.size, 0);
});

test('bursts share a frame and explicit navigation invalidates queued writes', async (t) => {
  const { viewport, follow, scroll, flushFrames, frames } = setup(t);
  await Promise.all(Array.from({ length: 20 }, () => follow.scrollToBottom(viewport)));
  assert.equal(frames.length, 1);
  follow.setReadingPosition(viewport, 150);
  scroll(150);
  flushFrames();
  assert.equal(viewport.scrollTop, 150);
  assert.equal(follow.userScrolledAway.value, true);
  await follow.forceScrollToBottom(viewport);
  scroll(300);
  assert.equal(follow.userScrolledAway.value, false);
  viewport.scrollHeight += 100;
  flushFrames();
  assert.equal(viewport.scrollTop, 400);
});

test('a one-pixel upward scroll pauses queued writes and later stream chunks', async (t) => {
  const { viewport, follow, scroll, flushFrames } = setup(t);
  await follow.scrollToBottom(viewport);
  assert.equal(viewport.scrollTop, 300);

  scroll(299);
  assert.equal(follow.userScrolledAway.value, true);
  flushFrames();
  assert.equal(viewport.scrollTop, 299);

  viewport.scrollHeight += 100;
  await follow.scrollToBottom(viewport);
  flushFrames();
  assert.equal(viewport.scrollTop, 299);
});

test('upward wheel input cancels an update before the scroll event arrives', async (t) => {
  const { viewport, follow, flushFrames } = setup(t);
  await follow.scrollToBottom(viewport);

  viewport.scrollHeight += 100;
  const update = follow.scrollToBottom(viewport);
  follow.handleWheel({ currentTarget: viewport, deltaY: -0.01 });
  await update;
  flushFrames();

  assert.equal(follow.userScrolledAway.value, true);
  assert.equal(viewport.scrollTop, 300);
});

test('zoom and upward scrolling inside a reasoning block leave chat following enabled', async (t) => {
  const { viewport, follow, flushFrames } = setup(t);
  await follow.scrollToBottom(viewport);
  const original = globalThis.getComputedStyle;
  globalThis.getComputedStyle = () => ({ overflowY: 'auto' });
  t.after(() => { globalThis.getComputedStyle = original; });
  const target = { parentElement: viewport, scrollTop: 10 };
  follow.handleWheel({ currentTarget: viewport, deltaY: -1, ctrlKey: true });
  follow.handleWheel({ currentTarget: viewport, target, deltaY: -1 });
  viewport.scrollHeight += 100;
  flushFrames();
  assert.equal(viewport.scrollTop, 400);
  target.scrollTop = 0;
  follow.handleWheel({ currentTarget: viewport, target, deltaY: -1 });
  assert.equal(follow.userScrolledAway.value, true);
});

test('following resumes once a downward scroll gets within two pixels of the bottom', async (t) => {
  const { viewport, follow, scroll, flushFrames } = setup(t);
  await follow.scrollToBottom(viewport);
  flushFrames();

  scroll(290);
  scroll(297);
  assert.equal(follow.userScrolledAway.value, true);
  scroll(298);
  assert.equal(follow.userScrolledAway.value, false);

  viewport.scrollHeight += 100;
  await follow.scrollToBottom(viewport);
  flushFrames();
  assert.equal(viewport.scrollTop, 400);
});

test('a queued write preserves an upward scrollbar move before its scroll event', async (t) => {
  const { viewport, follow, flushFrames } = setup(t);
  await follow.scrollToBottom(viewport);
  viewport.scrollTop -= 1;
  flushFrames();

  assert.equal(follow.userScrolledAway.value, true);
  assert.equal(viewport.scrollTop, 299);
});
