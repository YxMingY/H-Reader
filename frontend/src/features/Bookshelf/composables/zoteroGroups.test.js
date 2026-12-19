import test from 'node:test';
import assert from 'node:assert/strict';
import { groupPDFs } from './zoteroGroups.js';

test('group attachments by key, keep standalone items and prefer valid overrides', () => {
  const pdfs = ['supplement','Full Text','translation','standalone'].map((filename,i) => ({
    filename, key:String(i), owner:i===3?'other':'parent', book:{ title:'same', path:filename }
  }));
  const group = prefs => groupPDFs(pdfs, { parent:prefs });
  assert.equal(group().length,2);
  assert.equal(group()[0].attachments.length,3);
  assert.equal(group()[0].key,'1');
  assert.equal(group({recent:'2',pinned:'0'})[0].key,'0');
  assert.equal(group({recent:'2',pinned:'missing'})[0].key,'2');
});
