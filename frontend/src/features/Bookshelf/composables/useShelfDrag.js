import { onBeforeUnmount, watch } from 'vue';

export function copyModifier(event,platform=navigator.platform) {
  return /Mac/.test(platform) ? event.altKey : event.ctrlKey;
}

// Keep pointer capture until the pointer crosses the WebView boundary.
// Native file drags then take over, without issuing an internal move.
export function useShelfDrag(service,library,mode,active,selected,books,zotero,local,z) {
  let cancel=()=>{};
  onBeforeUnmount(()=>cancel());
  watch([library,mode,active],()=>cancel());
  return (book,event)=>{
    if (event.button!==0 || !event.isPrimary || event.pointerType==='touch' || local.busy.value ||
        event.target.closest('input,form,.attachments,.children button+button')) return;
    cancel();

    const node=event.currentTarget, id=event.pointerId, lib=library.value.id;
    const ops=mode.value?z:local;
    const list=mode.value ? zotero.value.pdfs.map(p=>p.book) : books.value;
    const files=selected.value.has(book.path)?list.filter(b=>selected.value.has(b.path)):[book];
    let ghost,started=false;
    const controller=new AbortController();
    const listen=(name,fn)=>window.addEventListener(name,fn,{capture:true,signal:controller.signal});
    function finish(){
      controller.abort();
      if(node.hasPointerCapture(id))node.releasePointerCapture(id);
      ghost?.remove();
      ops.drag(null);
      cancel=()=>{};
    }
    cancel=finish;

    const target=e=>document.elementFromPoint(e.clientX,e.clientY)?.closest('[data-shelf-path]')?.dataset.shelfPath;
    function move(e){
      if(e.pointerId!==id)return;
      if(!started){
        if(Math.hypot(e.clientX-event.clientX,e.clientY-event.clientY)<5)return;
        started=true;
        node.setPointerCapture(id);
        ops.drag(book);
        ghost=document.createElement('div');
        ghost.className='shelf-ghost';
        const cover=node.closest('.book-card')?.querySelector('.book-cover img');
        if(cover?.naturalWidth) {
          const canvas=document.createElement('canvas');
          canvas.width=104;
          canvas.height=136;
          canvas.getContext('2d').drawImage(cover,0,0,104,136);
          ghost.append(canvas);
        } else ghost.textContent='PDF';
        if(files.length>1)ghost.dataset.count=files.length;
        document.body.append(ghost);
        const block=click=>{click.preventDefault();click.stopImmediatePropagation()};
        window.addEventListener('click',block,{once:true,capture:true});
        controller.signal.addEventListener('abort',()=>setTimeout(()=>window.removeEventListener('click',block,true),0));
      }
      if(e.clientX<0 || e.clientY<0 || e.clientX>=innerWidth || e.clientY>=innerHeight){
        finish();
        service.DragPDFs(lib,files).catch(err=>local.notify(err.message||String(err)));
        return;
      }
      ghost.style.transform=`translate(${e.clientX+12}px,${e.clientY+10}px)`;
      const path=target(e);
      local.over.value=null;
      const effect=path===undefined ? null : ops.dragOver(e,path);
      ghost.classList.toggle('copy',effect==='copy');
    }
    listen('pointermove',move);
    listen('pointerup',e=>{
      if(e.pointerId!==id)return;
      if (!started && Math.hypot(e.clientX-event.clientX,e.clientY-event.clientY)>=5) {started=true; ops.drag(book)}
      const path=target(e);
      try { if(started && path!==undefined && ops.dragOver(e,path)) ops.drop(path,e); }
      finally {finish()}
    });
    listen('pointercancel',finish);
    listen('blur',e=>{if(e.target===window)finish()});
    listen('keydown',e=>{if(e.key==='Escape')finish()});
  };
}
