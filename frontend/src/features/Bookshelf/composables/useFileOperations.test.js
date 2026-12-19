import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ref, effectScope } from 'vue';
import { useFileOperations } from './useFileOperations.js';

const event = { clientX:28, clientY:43, currentTarget:{getBoundingClientRect:()=>({})}, preventDefault(){} };
function setup(t,root='/books') {
  const calls = [];
  const service = {
    ChangePDF:async (...args)=>calls.push(args),
    ChangeFolder:async (...args)=>calls.push(args),
  };
  const scope = effectScope();
  t.after(()=>scope.stop());
  const dirs = ref([{name:'A',path:'A',hasChildren:true},{name:'B',path:'A/B'}]);
  const ui = scope.run(()=>useFileOperations(service, ref({id:'local',path:root,kind:'folder'}),
    dirs, ref(''), ref(new Set()), ref(new Set()), ref([]), async()=>{}));
  return { ui, calls };
}

test('confirmation is anchored, names the target and waits for explicit confirmation',async t=>{
  const {ui,calls} = setup(t);
  ui.batch('trash',event,[{title:'Paper',path:'/books/Paper.pdf',version:'v1'}]);
  const pop = ui.popup.value;
  assert.equal(pop.x,28);
  assert.match(pop.label,/Paper/);
  assert.equal(calls.length,0);
  await pop.run();
  assert.deepEqual(calls,[['local','/books/Paper.pdf','v1','trash','']]);
});

test('nested destinations move and undo on each path style',async t=>{
  for (const [root,sep] of [['/books','/'],['C:\\books','\\']]) {
    const {ui,calls} = setup(t,root);
    const path = root+sep+'Paper.pdf';
    ui.batch('move',event,[{path,version:'v'}]);
    const choices=ui.popup.value.items.filter(Boolean);
    assert.equal(choices[0].disabled,true);
    await choices[1].children()[0].run();
    const dest=[root,'A','B'].join(sep);
    assert.deepEqual(calls[0],['local',path,'v','move',dest]);
    await ui.notice.value.undo();
    assert.deepEqual(calls[1],['local',dest+sep+'Paper.pdf','v','move',root+sep]);
  }
});

test('new folder starts blank and is created under the chosen parent',async t=>{
  const {ui,calls} = setup(t);
  ui.begin('A');
  assert.equal(ui.draft.value.name,'');
  ui.draft.value.name='Archive';
  ui.saveFolder();
  assert.deepEqual(calls,[['local','A','','create','Archive']]);
});
