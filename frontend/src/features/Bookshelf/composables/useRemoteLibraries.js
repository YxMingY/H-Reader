import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue';
import { Events } from '@wailsio/runtime';
import { api, state } from '../../DeviceConnection/devices.js';
import { remoteRows, mergeZotero, downloadPaths } from './remoteCatalog.js';

export function useRemoteLibraries(local, service, active, managerOpen) {
  const sources = shallowRef([]), current = shallowRef(null), error = ref('');
  const snapshots = shallowRef(new Map());
  const online = computed(()=>Object.keys(state.value.libraries || {}).filter(id=>state.value.libraries[id]));
  const matches = computed(()=>sources.value.filter(s=>s.Local && s.Local===local.activeLibrary.value?.id));
  const rows = computed(()=>snapshots.value.get(current.value?.id)?.rows);
  const activeLibrary = computed(()=>current.value || local.activeLibrary.value);
  const scanDir = computed(()=>current.value?.path || local.scanDir.value);
  const zoteroMode = computed(()=>current.value ? current.value.Kind==='zotero' : local.zoteroMode.value);
  const books = computed(()=>current.value ? rows.value?.pdfs.map(p=>p.book) || [] : local.books.value);
  const directories = computed(()=>current.value ? rows.value?.directories || [] : local.directories.value);
  const zoteroLibrary = computed(()=>current.value ? rows.value || {pdfs:[],collections:[]} :
    mergeZotero(local.zoteroLibrary.value,matches.value.map(s=>snapshots.value.get(s.id)?.rows).filter(Boolean)));
  let disposed = false, running = false, again = false, timer;
  async function catalog(s) {
    const before = snapshots.value.get(s.id);
    const data = JSON.parse(await api.RemoteCatalog(s.peer,s.ID,before?.revision || ''));
    if (disposed || data.Revision===before?.revision) return;
    snapshots.value = new Map(snapshots.value).set(s.id,{revision:data.Revision,rows:remoteRows(s,data)});
  }
  async function refresh() {
    if (disposed || !active()) return;
    if (running) { again=true; return; }
    running=true;
    try {
      const entries = [], issues = [];
      for (const peer of online.value) {
        const device = state.value.peers?.[peer]?.Name;
        if (!device) continue;
        try {
          const list = JSON.parse(await api.RemoteLibraries(peer)) || [];
          for (const s of list) entries.push({...s,peer,device,id:peer+'/'+s.ID,kind:'remote',path:device+' / '+s.Name});
        } catch(e) { issues.push(device+' · '+String(e)); }
      }
      if (disposed) return;
      if (JSON.stringify(entries)!==JSON.stringify(sources.value)) sources.value=entries;
      if(current.value && !entries.some(s=>s.id===current.value.id)) issues.push('远程书库已离线或停止共享');
      for (const s of entries) {
        if (s.id!==current.value?.id && !(local.zoteroMode.value && s.Local && s.Local===local.activeLibrary.value?.id)) continue;
        try { await catalog(s); } catch(e) { issues.push(s.device+' · '+String(e)); }
      }
      error.value=issues.join(' · ');
    } finally {
      running=false;
      if(again){again=false;void refresh();}
    }
  }
  watch([()=>online.value.join(','),active,local.activeLibrary,local.zoteroMode,managerOpen],refresh);
  onMounted(()=>{void refresh();timer=setInterval(refresh,15000);});
  onBeforeUnmount(()=>{disposed=true;clearInterval(timer);});
  async function open(s) {
    local.sourceBusy.value=true;
    local.sourceError.value='';
    try {
      await catalog(s);
      current.value=s;
      managerOpen.value=false;
      local.showOnboarding.value=false;
    } catch(e){local.sourceError.value=String(e);}
    finally{local.sourceBusy.value=false;}
  }

  const cached = new Map();
  const clearCached = () => cached.clear();
  window.addEventListener('remote-cache-cleared',clearCached);
  onBeforeUnmount(()=>window.removeEventListener('remote-cache-cleared',clearCached));
  const resumePlan=shallowRef(null), job=shallowRef(null), progress=ref(''), failure=ref(''), pending=shallowRef(null);
  let task, stopped=false;
  const stopProgress=Events.On('library:progress',({data})=>{
    if(!Array.isArray(data))return;
    const [id,n,total]=data;
    if(job.value?.id===id) progress.value=Math.floor(n/total*100)+'%';
  });
  onBeforeUnmount(()=>{stopProgress();task?.cancel();});
  function cancel(){ stopped=true; task?.cancel(); }
  function prepare(pdfs,action,whole=false){
    if(job.value || !pdfs.length) return;
    const files=pdfs.map(pdf=>({pdf, paths:whole ? downloadPaths(pdf,rows.value.collections) : [pdf.filename]}));
    const size=pdfs.reduce((sum,p)=>sum+p.book.remote.size,0);
    pending.value={files,action,whole,size,localID:local.activeLibrary.value?.id};
  }
  async function run(plan,read) {
    if(job.value)return;
    const {files,action,whole,localID}=plan;
    stopped=false;
    failure.value='';
    job.value={label:'正在准备…'};
    pending.value=null;
    let done=0, dir=plan.dir || '';
    resumePlan.value=null;
    try {
      if(action==='save' && !dir)dir=await service.ChooseDir();
      if(action==='save'&&!dir)return;
      for (const {pdf,paths} of files) {
        const {book}=pdf, {peer,library,id,target}=book.remote;
        job.value={id,saving:action==='save',label:(done+1)+' / '+files.length+' · '+pdf.filename};
        progress.value='';
        for(const path of paths){
          if(stopped)return;
          if(action==='read' && cached.has(book.path) && !online.value.includes(peer)) {
            const saved=cached.get(book.path);
            read({...book,id:saved,path:saved,remote:undefined});
            return;
          }
          task=action==='restore' ?
            api.RestoreRemotePDF(peer,library,id,localID,target.key,target.owner,target.filename,target.attachmentVersion) :
            api.RemotePDF(peer,library,id,dir,path);
          const saved=await task;
          if(action==='read')cached.set(book.path,saved);
          if(action==='read' && !stopped && active()) read({...book,id:saved,path:saved,remote:undefined});
        }
        done++;
      }
      if(whole && dir && !stopped){
        await service.AddLibrary('folder',dir);
        local.libraries.value=(await service.GetLibraryList()).entries;
      }

      if(action!=='read') failure.value=action==='restore'?'已处理 '+done+' 份附件，离线操作将在 Zotero 连接后提交':'已下载 '+done+' 份 PDF 到 '+dir;
    } catch(e){
      if(!stopped) failure.value='已完成 '+done+' 份。'+String(e);
    } finally {
      if(action==='restore' && !current.value) {
        try { await local.reconcile(); } catch(e) { failure.value=String(e); }
      }
      if(action==='save' && dir && done<files.length){
        resumePlan.value={...plan,dir,files:files.slice(done)};
        if(stopped)failure.value='已暂停，保留已接收的数据。';
      }else if(stopped)failure.value='已取消后续任务。';
      job.value=null;task=null;
    }
  }
  return {sources,current,error,activeLibrary,scanDir,zoteroMode,books,directories,zoteroLibrary,rows,
    refresh,open,prepare,run,resumePlan,job,progress,failure,pending,cancel};
}
