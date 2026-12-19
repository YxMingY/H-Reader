export function groupPDFs(pdfs, preferences) {
  const groups = new Map();
  for (const pdf of pdfs) {
    const key = pdf.owner || pdf.book.path;
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(pdf);
  }
  return Array.from(groups, ([owner, attachments]) => {
    const { pinned, recent } = preferences[owner] || {};
    const chosen = attachments.find(a => a.key === pinned)
      || attachments.find(a => a.key === recent)
      || attachments.find(a => /full[ _-]?text|全文/i.test(a.filename))
      || attachments[0];
    return { ...chosen, attachments, pinned };
  });
}
