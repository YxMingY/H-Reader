import test from 'node:test';
import assert from 'node:assert/strict';
import { ref, shallowRef } from 'vue';
import { useZoteroOperations } from './useZoteroOperations.js';

test('Zotero batch actions deduplicate siblings and only move from explicit memberships', async () => {
  const pdfs=['a','b'].map(path=>({owner:'BOOK1234',ownerVersion:5,collectionIds:[1],book:{path}}));
  const popup=shallowRef(), active=ref(''), search=ref(false), selected=ref(new Set(['a','b']));
  const local={popup,notice:ref(),busy:ref(false),notify(){},reset(){}};
  const folders=ref(new Map(['1','2'].map(path=>[path,{path,key:'folder'+path,label:path}])));
  let changes;
  const service={async ChangeZotero(id,server,rows){changes=rows;return {done:1}}};
  const z=useZoteroOperations(service,local,ref({id:'a'}),ref({pdfs,server:'test'}),folders,active,ref(new Set()),selected,search,()=>{});
  const actions=()=>{z.batch({preventDefault(){}});return popup.value.items};
  assert.equal(actions().length,1);
  active.value='2';assert.equal(actions().length,1);
  active.value='1';search.value=true;assert.equal(actions().length,1);
  search.value=false;await actions()[1].children()[0].run();
  assert.deepEqual(changes,[{action:'move',key:'BOOK1234',version:5,source:'folder1',target:'folder2'}]);
});

import { copyModifier } from './useShelfDrag.js';
test('drag defaults to move and platform modifier opts into copy',()=>{
  assert.equal(copyModifier({altKey:false,metaKey:true},'MacIntel'),false);
  assert.equal(copyModifier({altKey:true},'MacIntel'),true);
  assert.equal(copyModifier({ctrlKey:false,shiftKey:true},'Win32'),false);
  assert.equal(copyModifier({ctrlKey:true},'Win32'),true);
});

test('Zotero moves from a named collection, adds from All, rejects read-only drops',async()=>{
  const book={path:'sample.pdf'};
  const data=ref({server:'qa',pdfs:[{book,owner:'BOOK1234',ownerVersion:5,collectionIds:[1]}]});
  const active=ref('1'), local={popup:shallowRef(),notice:ref(),busy:ref(false),over:ref(),notify(){},reset(){}};
  const folders=ref(new Map(['1','2'].map(path=>[path,{path,key:'folder'+path,label:path}])));
  const actions=[];
  const service={async ChangeZotero(id,server,rows){actions.push(rows[0].action);return {done:1}}};
  const z=useZoteroOperations(service,local,ref({id:'a'}),data,folders,active,ref(new Set()),ref(new Set()),ref(false),()=>{});
  for(const [source,copy] of [['1',false],['1',true],['',false]]){
    active.value=source;
    z.drag(book);
    z.drop('2',{altKey:copy,ctrlKey:copy});
    await new Promise(resolve=>setImmediate(resolve));
  }
  data.value.server='';z.drag(book);z.drop('2',{});
  assert.deepEqual(actions,['move','add','add']);
});
