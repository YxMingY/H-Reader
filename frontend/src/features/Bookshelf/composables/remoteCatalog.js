// Never interpret a peer's path as a local path. A real filesystem path is
// assigned only after the Go client has verified the downloaded PDF.
export function remoteRows(source, catalog) {
  const folders = new Set();
  const pdfs = (catalog.Files || []).map(file => {
    const { PDF: pdf, ID, Relative, Size } = file;
    const parts = Relative.split('/');
    for (let i = 1; i < parts.length; i++) folders.add(parts.slice(0,i).join('/'));
    const remote = { peer:source.peer, library:source.ID, device:source.device,
      id:ID, relative:Relative, size:Size };
    const book = { ...pdf.book, path:'remote:' + JSON.stringify([source.peer,source.ID,ID]), remote };
    return { ...pdf, book, collectionIds:pdf.collectionIds || [] };
  });
  return { pdfs, collections:catalog.Collections || [], directories:[...folders].map(path=>({path})) };
}

export function mergeZotero(local, matches) {
  if (!local || !matches.length) return local;
  const pdfs = [...(local.pdfs || [])];
  const keys = new Set(pdfs.map(p=>p.key));
  const missing = new Map((local.missingPDFs || []).map(p=>[p.key,p]));
  const collections = [...(local.collections || [])];
  const ids = new Set(collections.map(c=>c.id));
  for (const rows of matches) {
    for (const c of rows.collections) {
      if (!ids.has(c.id)) { collections.push({...c,remote:true}); ids.add(c.id); }
    }
    for (const item of rows.pdfs) {
      if (keys.has(item.key)) continue;
      keys.add(item.key);
      const target = missing.get(item.key);
      if (!target || target.owner !== item.owner) { pdfs.push(item); continue; }
      const book = {...item.book, title:target.book.title, remote:{...item.book.remote,target}};
      pdfs.push({...target,book});
    }
  }
  return {...local,pdfs,collections};
}

export function downloadPaths(pdf, collections) {
  if (!collections.length || !pdf.collectionIds.length) return [pdf.book.remote.relative];
  const byID = new Map(collections.map(c=>[c.id,c]));
  return pdf.collectionIds.map(id=>{
    const path = [pdf.filename], visited = new Set();
    while (byID.has(id) && !visited.has(id)) {
      visited.add(id);
      const row = byID.get(id);
      path.unshift(row.name.replace(/[\\/:]/g,'_').replace(/[. ]+$/,'') || '未命名');
      id = row.parentId;
    }
    return path.join('/');
  });
}
