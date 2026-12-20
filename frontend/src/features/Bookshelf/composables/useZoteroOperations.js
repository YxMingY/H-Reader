import { copyModifier } from './useShelfDrag.js';
import { computed, watch } from 'vue';

export function useZoteroOperations(service, local, library, data, folders, active, expanded, selected, globalSearch, refresh) {
  const { popup, draft, busy, over, notify } = local;
  const server = computed(() => data.value?.offline ? 'offline' : data.value?.server);
  const allowed = computed(() => !!server.value);
  let dragged;
  watch([server, () => library.value?.id], () => { dragged = null; local.reset(); });
  const folder = path => folders.value.get(path);
  const at = event => ({ x:event.clientX || event.x || 8, y:event.clientY || event.y || 8 });
  const option = (label,run,icon='move') => ({label,run,icon,danger:icon==='trash'});
  function menu(event, items) {
    event.preventDefault();
    if (!busy.value) popup.value = { ...at(event), items };
  }
  function confirm(event, label, run, action) {
    popup.value = { ...at(event), label, run, action };
  }
  async function save(changes, undo='') {
    if (busy.value || !allowed.value) return;
    const id = library.value.id, instance = server.value;
    busy.value = true;
    local.notice.value = null;
    try {
      const result = await service.ChangeZotero(id, instance, changes, undo);
      if (library.value?.id !== id || instance !== server.value) return;
      const message = result.problem ? (result.done ? `已完成 ${result.done} 项。` : '') + result.problem
        : undo ? '已撤销' : instance==='offline' ? `已暂存 ${result.done} 项，待同步` : `已在 Zotero 更新 ${result.done} 项`;
      notify(message, result.undo ? () => save([], result.undo) : null);
      if (result.done) selected.value.clear();
    } catch (error) { notify(error.message || String(error)); }
    finally { busy.value = false; await refresh(); }
  }
  function begin(path, current) {
    const parent = folder(path)?.key ? path : '';
    if (parent) expanded.value.add(parent);
    draft.value = {parent,folder:current,name:current?.name || ''};
  }
  function saveFolder() {
    if (!draft.value || busy.value) return;
    const {parent,folder:row,name} = draft.value;
    draft.value = null;
    return save([row ? {action:'rename',key:row.key,version:row.version,name} : {action:'create',target:folder(parent)?.key || '',name}]);
  }
  function destinations(label,run,exclude=()=>false,root=false) {
    const rows = [...folders.value.values()].filter(f=>f.key && !exclude(f));
    if (root) rows.unshift({label:'顶层',key:''});
    return { label,icon:'move',disabled:!rows.length,children:rows.length ? () => rows.map(f=>option(f.label,()=>run(f.key))) : null };
  }
  function folderMenu(event,path,blank) {
    if (!allowed.value) return;
    const row = folder(path);
    const items = [option(row?.key ? '新建子分类' : '新建分类',()=>begin(path),'folder')];
    if (!blank && row?.key) {
      const base = {key:row.key,version:row.version};
      items.push(option('重命名',()=>begin(row.ancestors.at(-1),row),'rename'),
        destinations('移动到',target=>save([{...base,action:'nest',target}]), f=>f.path===path || f.ancestors.includes(path),true),null,
        option('分类移到回收站',e=>confirm(e,`将「${row.name}」及其子分类移到 Zotero 回收站？文献会保留。`,()=>save([{...base,action:'trashCollection'}])),'trash'));
    }
    menu(event,items);
  }
  const pdfs = () => data.value?.pdfs || [];
  const find = book => pdfs().find(p=>p.book.path===book.path);
  const chosen = () => [...new Map(pdfs().filter(p=>selected.value.has(p.book.path)).map(p=>[p.owner,p])).values()];
  function memberships(rows) {
    const current = folder(active.value);
    const source = !globalSearch.value && current?.key && rows.every(p=>p.collectionIds.map(String).includes(current.path)) ? current.key : '';
    const apply = (action,target) => save(rows.map(p=>({action,key:p.owner,version:p.ownerVersion,source,target})));
    const items = [destinations('添加到分类',key=>apply('add',key),f=>rows.every(p=>p.collectionIds.map(String).includes(f.path)))];
    if (source) items.push(destinations('移动到分类',key=>apply('move',key),f=>f.key===source),option('从当前分类移除',()=>apply('remove','')));
    return {items,apply,source};
  }
  function batch(event) { const rows=chosen(); if (rows.length) menu(event,memberships(rows).items); }
  function fileMenu(event,book,rename,open,exportBooks,child) {
    const p = find(book);
    if (!p) return;
    const attachment = child || p.owner===p.key;
    const base = attachment ? {key:p.key,version:p.attachmentVersion} : {key:p.owner,version:p.ownerVersion};
    const items = [option('打开 PDF',()=>open(book),'open'),option('导出阅读数据',()=>exportBooks([book.path]),'export')];
    if (allowed.value) {
      items.push(null,option(attachment?'修改附件标题':'修改文献标题',()=>rename({...book,title:attachment?p.attachmentTitle:book.title},
        name=>save([{...base,action:attachment?'attachmentTitle':'title',name}])),'rename'));
      if (!child || p.owner===p.key) items.push(...memberships([p]).items);
      if (attachment) items.push(option('移至其他文献…',e=>{
        popup.value={...at(e),targets:(data.value.targets||[]).filter(t=>t.key!==p.owner),pick:(target,ev)=>{
          const extra = p.owner===p.key && p.collectionIds.length ? '原分类会一并转给目标文献。' : '';
          confirm(ev,`将「${p.filename}」移至「${target.title}」？${extra}更改会随 Zotero 同步。`,()=>save([{...base,action:'reassign',source:p.owner===p.key?'':p.owner,target:target.key,targetVersion:target.version}]),'移动');
        }};
      }));
      items.push(null,option(attachment?'附件移到回收站':'整条文献移到回收站',e=>confirm(e,
        (attachment?`仅将附件「${p.filename}」`:`将「${book.title}」及其全部附件和笔记`)+ '移到 Zotero 回收站？更改会随 Zotero 同步。',
        ()=>save([{...base,action:attachment?'trashAttachment':'trashItem'}])),'trash'));
    }
    menu(event,items);
  }
  function drag(book) {
    dragged=null; over.value=null;
    if (!book || !allowed.value || !find(book)) return;
    dragged=memberships(selected.value.has(book.path)?chosen():[find(book)]);
  }
  function dragOver(e,path) {
    const target=folder(path)?.key;
    if (!dragged || !target || target===dragged.source) return;
    over.value=path;
    return dragged.source && !copyModifier(e)?'move':'copy';
  }
  function drop(path,e) {
    const effect=dragOver(e,path);
    if (effect) dragged.apply(effect==='move'?'move':'add',folder(path).key);
    drag(null);
  }
  return {allowed,begin,saveFolder,folderMenu,fileMenu,batch,drag,dragOver,drop};
}
