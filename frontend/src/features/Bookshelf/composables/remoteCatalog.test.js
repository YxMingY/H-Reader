import test from 'node:test';
import assert from 'node:assert/strict';
import { mergeZotero, remoteRows, downloadPaths } from './remoteCatalog.js';

test('merged shelf prefers local, fills only matching missing attachments and deduplicates peers',()=>{
  const pdf = (key,owner='parent')=>({key,owner,book:{title:key,path:'/private/'+key},collectionIds:[2],filename:key+'.pdf'});
  const local = {pdfs:[pdf('local')], missingPDFs:[pdf('missing'),pdf('moved')], collections:[]};
  const files = [pdf('local'),pdf('missing'),pdf('other'),pdf('moved','another')];
  const rows = remoteRows({ID:'shared',peer:'device'},{
    Files:files.map(p=>({PDF:p,ID:p.key,Relative:p.filename})),
    Collections:[{id:1,parentId:0,name:'top'},{id:2,parentId:1,name:'sub'}]
  });
  const merged=mergeZotero(local,[rows,rows]);
  assert.equal(local.pdfs.length,1);
  assert.equal(merged.pdfs.length,4);
  assert.equal(merged.pdfs[0].book.remote,undefined);
  assert.equal(merged.pdfs[1].book.remote.target.key,'missing');
  assert.ok(merged.pdfs[1].book.path.startsWith('remote:'));
  assert.equal(merged.pdfs[3].book.remote.target,undefined);
  assert.deepEqual(downloadPaths(rows.pdfs[1],rows.collections),['top/sub/missing.pdf']);
  assert.equal(mergeZotero(local,[]),local);
});
