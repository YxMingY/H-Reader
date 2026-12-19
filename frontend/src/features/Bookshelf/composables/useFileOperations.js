import { copyModifier } from './useShelfDrag.js';
import { computed, ref, shallowRef, watch, onBeforeUnmount } from 'vue';

const join = (parent, name) => parent ? parent + '/' + name : name;
const parentOf = path => path.split('/').slice(0,-1).join('/');
const contains = (parent,path) => path === parent || path.startsWith(parent + '/');

export function useFileOperations(service, library, folders, active, expanded, selected, selection, refresh) {
  const editable = computed(() => library.value?.kind === 'folder');
  const popup = shallowRef(null), notice = shallowRef(null), draft = ref(null);
  const dragged = shallowRef(null), over = ref(null), busy = ref(false);
  let timer;
  const root = computed(() => library.value?.path || '');
  const separator = computed(() => root.value.startsWith('/') ? '/' : '\\');
  function absolute(path) {
    const sep = separator.value, dir = root.value;
    return path ? dir + (dir.endsWith(sep) ? '' : sep) + path.replaceAll('/',sep) : dir;
  }
  function reset() {
    popup.value = draft.value = dragged.value = over.value = notice.value = null;
    clearTimeout(timer);
  }
  watch(root, reset);
  onBeforeUnmount(reset);

  function notify(message, undo) {
    clearTimeout(timer);
    notice.value = { message, undo };
    timer = setTimeout(() => notice.value = null, undo ? 8500 : 4500);
  }
  async function perform(task) {
    if (busy.value) return;
    busy.value = true;
    notice.value = null;
    try { await task(); }
    catch (e) { notify(e.message || String(e)); }
    finally {
      busy.value = false;
      selected.value.clear();
      await refresh();
    }
  }
  function show(event, items, confirm) {
    if (busy.value) return;
    const rect = event.currentTarget.getBoundingClientRect();
    popup.value = { x:event.clientX || rect.left, y:event.clientY || rect.bottom, items, ...confirm };
  }
  function ask(event,label,run) {
    show(event,null,{ label:'将' + label + '移到回收站？', run });
  }
  function begin(parent, folder, after) {
    for (const dir of folders.value) {
      if (contains(dir.path,parent)) expanded.value.add(dir.path);
    }
    draft.value = {parent, folder, after, name:folder?.name || ''};
  }
  function saveFolder() {
    const edit = draft.value;
    if (!edit || busy.value) return;
    const {parent, folder, name, after} = edit;
    const path = join(parent,name);
    void perform(async () => {
      if (folder?.path !== path) {
        await service.ChangeFolder(library.value.id,folder?.path || parent,folder?.version || '',folder?'rename':'create',name);
      }
      draft.value = null;
      if (folder) relocate(folder.path,path);
      else if (!after) active.value = path;
      if (after) await after(path);
      else notify(folder ? '文件夹已重命名' : '已新建「'+name+'」');
    });
  }
  function relocate(from,to) {
    const replace = p => contains(from,p) ? to + p.slice(from.length) : p;
    active.value = replace(active.value);
    expanded.value = new Set([...expanded.value].map(replace));
    for (const dir of folders.value) if (contains(dir.path,to)) expanded.value.add(dir.path);
  }

  function destinations(parent, blocked, current, run) {
    const items = [];
    if (!parent) items.push({label:'书库根目录',icon:'folder',disabled:current(''),run:()=>perform(()=>run(''))},null);
    for (const dir of folders.value) {
      if (parentOf(dir.path)!==parent || dir.path===blocked) continue;
      items.push({label:dir.name,icon:'folder',disabled:current(dir.path),
        run:()=>perform(()=>run(dir.path)),
        children:dir.hasChildren ? ()=>destinations(dir.path,blocked,current,run) : null});
    }
    if (items.at(-1)) items.push(null);
    items.push({label:'新建文件夹',icon:'add',run:()=>begin(parent,null,run)});
    return items;
  }
  function moveFolder(folder,to,undo=false) {
    const src = folder.path, path = join(to,folder.name);
    const old = parentOf(src), id = library.value.id;
    return service.ChangeFolder(id,src,folder.version,'move',to).then(() => {
      if (library.value?.id!==id) return;
      relocate(src,path);
      notify(undo?'已撤销移动':'已移动到「'+(to.split('/').at(-1)||'书库根目录')+'」',
        undo ? null : ()=>perform(()=>moveFolder({...folder,path},old,true)));
    });
  }
  function folderMenu(event,path,blank=false) {
    if (!editable.value || event.target.closest('input')) return;
    event.preventDefault();
    const folder = folders.value.find(f=>f.path===path);
    const items = [
      {label:folder && !blank?'新建子文件夹':'新建文件夹',icon:'add',run:()=>begin(path)},
      {label:'显示所在位置',icon:'reveal',run:()=>service.OpenInExplorer(absolute(path))},
    ];
    if (blank) items.push({label:'刷新',icon:'refresh',run:refresh});
    else if (folder) {
      items.push(null,{label:'重命名',icon:'rename',run:()=>begin(parentOf(path),folder)},
        {label:'移动到',icon:'move',children:()=>destinations('',path,p=>p===parentOf(path),p=>moveFolder(folder,p))});
      if (folder.empty) items.push(null,{label:'移到回收站',danger:true,icon:'trash',run:e=>ask(e,'空文件夹「'+folder.name+'」',
        ()=>perform(async()=>{
          await service.ChangeFolder(library.value.id,path,folder.version,'trash','');
          if (active.value===path) active.value=parentOf(path);
          notify('空文件夹已移到回收站');
        }))});
    }
    show(event,items);
  }

  function parent(file) {
    const split = file.path.lastIndexOf(separator.value);
    return file.path.slice(0,split) || separator.value;
  }
  function append(dir, name) {
    return dir + (dir.endsWith(separator.value) ? '' : separator.value) + name;
  }
  const same = (file,path) => append(parent(file),'') === append(absolute(path),'');
  async function changeFiles(files,to,undo=false,copy=false) {
    const id = library.value.id;
    const moved = [], errors = [];
    for (const file of files) {
      const dest = undo ? file.original : to;
      if (dest && append(parent(file),'') === append(dest,'')) continue;
      try {
        await service.ChangePDF(id,file.path,file.version,copy?'copy':dest?'move':'trash',dest || '');
        const name = file.path.split(separator.value).at(-1);
        moved.push(dest ? {...file, original:append(parent(file),''), path:append(dest,name)} : file);
      } catch (e) { errors.push(e.message || String(e)); }
    }
    if (library.value?.id!==id) return;
    const message = copy?'已复制 '+moved.length+' 份 PDF':undo?'已撤销移动':to?'已移动 '+moved.length+' 份 PDF':moved.length+' 份 PDF 已移到回收站';
    notify(errors.length ? (moved.length ? message+' · ' : '')+errors.length+' 份失败，'+errors[0] : message,
      !copy && !undo && to && moved.length ? ()=>perform(()=>changeFiles(moved,null,true)) : null);
  }
  const targets = files => destinations('',null,p=>files.every(f=>same(f,p)),p=>changeFiles(files,absolute(p)));
  function batch(action,event,files=selection.value) {
    if (action==='move') show(event,targets(files));
    else ask(event,files.length===1?'「'+files[0].title+'」':'所选 '+files.length+' 份 PDF',()=>perform(()=>changeFiles(files)));
  }
  function fileMenu(event,book,rename,open,exportBook) {
    const files = selected.value.has(book.path) ? selection.value : [book];
    const items = [
      {label:'打开阅读',icon:'open',run:()=>open(book)},
      {label:'显示所在位置',icon:'reveal',run:()=>service.OpenInExplorer(book.path)},
    ];
    if (editable.value) items.push(null,{label:'重命名',icon:'rename',hint:'F2',run:()=>rename(book)},
      {label:files.length>1?'移动所选到':'移动到',icon:'move',children:()=>targets(files)});
    items.push(null,{label:'导出阅读数据',icon:'export',run:()=>exportBook([book.path])});
    if (editable.value) items.push(null,{label:'移到回收站',danger:true,icon:'trash',run:e=>batch('trash',e,files)});
    show(event,items);
  }
  function drag(book) {
    dragged.value=null;
    over.value=null;
    if (!book || !editable.value) return;
    const files=selected.value.has(book.path)?selection.value:[book];
    if (!files.some(f=>f.protected)) dragged.value=files;
  }
  function dragOver(event,path) {
    if (!editable.value || !dragged.value || dragged.value.every(f=>same(f,path)) ||
        folders.value.some(f=>f.path===path && f.protected)) return;
    over.value=path;
    return copyModifier(event)?'copy':'move';
  }
  function drop(path,event) {
    const action=dragOver(event,path), files=dragged.value;
    drag(null);
    if (action) void perform(()=>changeFiles(files,absolute(path),false,action==='copy'));
  }
  return { notify, editable, popup, draft, notice, busy, over, begin, saveFolder, folderMenu, fileMenu, batch, drag, dragOver, drop, reset };
}
