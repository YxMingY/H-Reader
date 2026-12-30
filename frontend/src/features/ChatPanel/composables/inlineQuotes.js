// Use rendered text offsets, not Markdown offsets. Exclude copy controls and
// KaTeX's duplicate accessibility layer in both selection and replay.
function textParts(root) {
  const walker = document.createTreeWalker(root, 4); // NodeFilter.SHOW_TEXT
  const parts = [];
  let text = '';
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (!node.data || node.parentElement?.closest('button, .answer-diagram, .katex-mathml, script, style, svg')) continue;
    parts.push({ node, start: text.length, end: text.length + node.length });
    text += node.data;
  }
  return { text, parts };
}

export function captureQuote(root, range) {
  const { text, parts } = textParts(root);
  let start, end;
  for (const part of parts) {
    if (!range.intersectsNode(part.node)) continue;
    const from = part.start + (part.node === range.startContainer ? range.startOffset : 0);
    const to = part.node === range.endContainer ? part.start + range.endOffset : part.end;
    if (from >= to) continue;
    start ??= from;
    end = to;
  }
  if (start == null) return null;
  const raw = text.slice(start, end);
  start += raw.length - raw.trimStart().length;
  end -= raw.length - raw.trimEnd().length;
  if (start >= end) return null;
  return {
    quote: text.slice(start, end),
    quoteAnchor: { start, end, prefix: text.slice(Math.max(0, start - 32), start), suffix: text.slice(end, end + 32) },
  };
}

export function locateQuote(text, quote, anchor) {
  if (!quote) return null;
  const matches = i => !anchor ||
    (text.slice(0, i).endsWith(anchor.prefix || '') && text.startsWith(anchor.suffix || '', i + quote.length));
  if (anchor && anchor.start >= 0 && anchor.end === anchor.start + quote.length &&
      text.startsWith(quote, anchor.start) && matches(anchor.start)) return anchor;
  // A legacy record without offsets must identify one unambiguous occurrence.
  let result;
  for (let i = text.indexOf(quote); i >= 0; i = text.indexOf(quote, i + 1)) {
    if (!matches(i)) continue;
    if (result) return null;
    result = { start: i, end: i + quote.length };
  }
  return result || null;
}

// A single underline opens the latest turn of the thread, not its first
// question. Markers are keyed by the immutable first inline node.
export function inlineThreads(tree) {
  const bySource = new Map();
  for (const leaf of tree.nodes.values()) {
    if (leaf.kind !== 'inline' || tree.children.get(leaf.nodeId)?.some(m => m.kind === 'inline')) continue;
    const source = tree.source(leaf.nodeId);
    if (!source) continue;
    let first = leaf;
    while (first.parentId !== source) first = tree.nodes.get(first.parentId);
    if (!bySource.has(source)) bySource.set(source, []);
    bySource.get(source).push({ root: first.nodeId, id: leaf.nodeId, quote: first.quote,
      anchor: first.quoteAnchor, question: first.content });
  }
  return bySource;
}

// Keep the selected path when it contains the question. Otherwise use the
// same leaf order as the quote picker, skipping paths promoted to the transcript.
export function inlineTipFor(tree, target, selected) {
  const contains = id => {
    while (tree.nodes.get(id)?.kind === 'inline') {
      if (id === target) return true;
      id = tree.nodes.get(id).parentId;
    }
    return false;
  };
  const choices = inlineThreads(tree).get(tree.source(target)) || [];
  const leaves = choices.filter(({ id }) => !tree.promoted.has(id));
  if (leaves.some(({ id }) => id === selected) && contains(selected)) return selected;
  return leaves.findLast(({ id }) => contains(id))?.id;
}

// Split only the text leaves in a detached template; never rewrite source
// Markdown or nest interactive buttons in the answer. Overlaps share a span.
export function markQuotes(html, threads) {
  if (!threads?.length) return html;
  const template = document.createElement('template');
  template.innerHTML = html;
  const { text, parts } = textParts(template.content);
  const ranges = [];
  for (const thread of threads) {
    const match = locateQuote(text, thread.quote, thread.anchor);
    if (match) ranges.push({ ...match, root: thread.root });
  }
  if (!ranges.length) return html;
  const focusable = new Set();
  for (const { node, start, end } of parts) {
    const hits = ranges.filter(r => r.start < end && r.end > start);
    if (!hits.length) continue;
    const cuts = new Set([start, end]);
    for (const hit of hits) {
      cuts.add(Math.max(start, hit.start));
      cuts.add(Math.min(end, hit.end));
    }
    const fragment = document.createDocumentFragment();
    let from = start;
    for (const to of [...cuts].sort((a, b) => a - b)) {
      if (to === from) continue;
      const ids = [...new Set(hits.filter(r => r.start < to && r.end > from).map(r => r.root))];
      const value = text.slice(from, to);
      if (!ids.length) fragment.append(value);
      else {
        const span = document.createElement('span');
        span.dataset.askRoots = JSON.stringify(ids);
        span.className = 'inline-quote';
        span.title = '查看原地问';
        span.setAttribute('role', 'button');
        if (ids.some(id => !focusable.has(id))) span.tabIndex = 0;
        ids.forEach(id => focusable.add(id));
        span.textContent = value;
        fragment.append(span);
      }
      from = to;
    }
    node.replaceWith(fragment);
  }
  return template.innerHTML;
}
