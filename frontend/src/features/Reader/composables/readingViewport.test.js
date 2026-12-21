import test from 'node:test';
import assert from 'node:assert/strict';
import { fittedWidth, restoredWidth } from './readingViewport.js';

test('manual zoom is relative to the available PDF area on the receiving device', () => {
  const view = { fit: false, width: 1200, ratio: 1200 / fittedWidth(840) };
  assert.equal(restoredWidth(view, 840), 1200);
  assert.equal(restoredWidth(view, 640), 900);
  assert.equal(restoredWidth(view, 4040), 4800);
  assert.equal(restoredWidth({ ...view, fit: true }, 640), 600);
  assert.equal(restoredWidth({ fit: false, width: 950 }, 640), 950);
});
