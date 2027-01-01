import assert from 'node:assert/strict';
import test from 'node:test';
import { visiblePage } from './useScrollPage.js';

function reader(scrollTop = 100) {
    return {
        scrollTop, scrollHeight: 1000, clientHeight: 100, clientWidth: 100,
        clientTop: 2, clientLeft: 2,
        getBoundingClientRect: () => ({ top: 8, left: 8 }),
    };
}

function page(top, bottom, width = 100) {
    return { getBoundingClientRect: () => ({
        top: top + 10, bottom: bottom + 10, left: 10, right: width + 10,
    }) };
}

test('两页交界保留当前页，面积优势达到视口的 10% 时双向切换', () => {
    function pick(split, current) {
        return visiblePage(reader(), [null, page(-150, split), page(split, 180)],
            2, current, new Set([1, 2]));
    }
    for (const current of [1, 2]) {
        for (const split of [46, 50, 54]) assert.equal(pick(split, current), current);
        assert.equal(pick(45, current), 2);
        assert.equal(pick(55, current), 1);
        assert.equal(pick(2, current), 2);
    }
});

test('扣除页间空隙，按视口裁剪后的宽高计算面积', () => {
    const refs = [null, page(-20, 60, 25), page(65, 140, 200)];
    assert.equal(visiblePage(reader(), refs, 2, 1, new Set()), 2);
    refs[1] = page(-20, 60);
    assert.equal(visiblePage(reader(), refs, 2, 2, new Set()), 1);
});

test('窗口高度变化后重新判定，多张完整页面面积相等时选中心页', () => {
    const box = reader();
    const refs = [null, page(0, 30), page(35, 65), page(70, 100)];
    assert.equal(visiblePage(box, refs, 3, 1, new Set()), 2);
    box.clientHeight = 32;
    assert.equal(visiblePage(box, refs, 3, 2, new Set()), 1);
});

test('首尾强制选页，无滚动范围时按实际画面判定', () => {
    assert.equal(visiblePage(reader(0), {}, 5, 3, new Set()), 1);
    assert.equal(visiblePage(reader(899), {}, 5, 3, new Set()), 5);
    const box = reader(0);
    box.scrollHeight = 100;
    assert.equal(visiblePage(box, [null, page(0, 12), page(16, 100)], 2, 1, new Set()), 2);
});

test('快速跨页时忽略过期预加载集合，避免逐页读取布局', () => {
    let reads = 0;
    const refs = new Proxy({}, { get(_, n) {
        reads++;
        const top = (Number(n) - 8000) * 110;
        return page(top, top + 100);
    } });
    for (const candidate of [1, 9000]) {
        reads = 0;
        assert.equal(visiblePage(reader(), refs, 10000, candidate, new Set([candidate])), 8000);
        assert.ok(reads < 25);
    }
});
