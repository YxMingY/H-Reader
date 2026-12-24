import test from 'node:test';
import assert from 'node:assert/strict';
import { createRenderer, nextTick, ref } from 'vue';
import { useScaleAdjust } from './useScaleAdjust.js';

test('fit centers the page despite extra overflow and unchanged width', async t => {
    const reader = ref({
        clientWidth: 1000, scrollWidth: 1000, scrollLeft: 0, scrollTop: 315,
        clientLeft: 1, clientTop: 2, clientHeight: 700,
        getBoundingClientRect: () => ({ left: 120, top: 48 }),
        addEventListener() {}, removeEventListener() {},
    });
    const width = ref(960);
    let resize, scale, anchor, renders = 0;
    const original = globalThis.ResizeObserver;
    globalThis.ResizeObserver = class {
        constructor(callback) { resize = callback; }
        observe() {}
        disconnect() {}
    };
    t.after(() => {
        if (original) globalThis.ResizeObserver = original;
        else delete globalThis.ResizeObserver;
    });
    const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} });
    const app = renderer.createApp({
        setup() {
            scale = useScaleAdjust(() => renders++, reader, width, (w, point) => {
                width.value = w;
                anchor = point;
            });
            return () => null;
        },
    });
    app.mount({});
    t.after(() => app.unmount());

    reader.value.clientWidth = 600;
    reader.value.scrollLeft = 120;
    resize();
    await nextTick();
    assert.equal(width.value, 560);
    assert.equal(reader.value.scrollLeft, 0);
    reader.value.scrollLeft = 90;
    scale.FitWidth();
    await nextTick();
    assert.equal(reader.value.scrollLeft, 0);
    assert.equal(reader.value.scrollTop, 315);
    assert.equal(renders, 1);

    scale.FitWidth();
    scale.ZoomIn();
    assert.deepEqual(anchor, { x: 421, y: 400 });
    reader.value.scrollLeft = 12;
    reader.value.clientWidth = 1000;
    resize();
    await nextTick();
    assert.equal(width.value, 616);
    assert.equal(reader.value.scrollLeft, 12);
    scale.ZoomOut();
    assert.deepEqual(anchor, { x: 621, y: 400 });
    scale.FitWidth();
    await nextTick();
    assert.equal(width.value, 960);
    assert.equal(reader.value.scrollLeft, 0);
});
