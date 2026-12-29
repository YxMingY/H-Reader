const renderers = new Map([
  ['svg', async source => (await import('./svg.js')).validateSvg(source)],
  ['mermaid', async source => (await import('./mermaid.js')).renderMermaid(source)],
]);

// Locate the outer closing tag without treating quoted attributes, comments
// or CDATA as markup. The SVG validator handles the actual XML parsing.
function svgEnd(source) {
  const markup = /<!--[\s\S]*?-->|<!\[CDATA\[[\s\S]*?\]\]>|<\/?svg(?=[\s/>])(?:[^"'>]|"[^"]*"|'[^']*')*>/g;
  let depth = 0;
  for (const match of source.matchAll(markup)) {
    const tag = match[0];
    if (tag.startsWith('<!')) continue;
    if (tag.startsWith('</')) depth--;
    else if (!tag.endsWith('/>')) depth++;
    if (depth === 0) return match.index + tag.length;
  }
  return null;
}

export function registerSvgBlocks(md) {
  md.block.ruler.before('fence', 'svg_block', (state, start, limit, silent) => {
    if (!state.env.diagrams || state.sCount[start] - state.blkIndent >= 4) return false;
    const offset = state.bMarks[start] + state.tShift[start];
    if (!/^<svg(?=[\s/>]|$)/.test(state.src.slice(offset, state.eMarks[start]))) return false;
    if (silent) return true;

    const block = state.getLines(start, limit, state.blkIndent, false);
    let source = block;
    let line = start;
    let tail;
    do {
      const end = svgEnd(source);
      const content = end === null ? source : source.slice(0, end);
      const rest = end === null ? '' : source.slice(end);
      tail = rest.split('\n', 1)[0].trim();
      // Keep a drawing mounted when prose arrives on its closing line. Inline
      // examples such as "<svg/> is a tag" stay ordinary Markdown.
      if (tail && !/^<svg\b[^>]*\s(?:viewBox|width|height)\s*=/i.test(content)) {
        if (source === block) return false;
        tail = source.split('\n', 1)[0].trim();
        break;
      }
      state.line = line + content.split('\n').length;
      const token = state.push('svg_block', '', 0);
      token.map = [line, state.line];
      token.content = content;
      token.meta = { closed: end !== null };
      line = state.line - 1;
      source = rest.trimStart();
    } while (/^<svg(?=[\s/>]|$)/.test(tail));
    if (tail) {
      state.push('paragraph_open', 'p', 1);
      const inline = state.push('inline', '', 0);
      inline.content = tail;
      inline.children = [];
      state.push('paragraph_close', 'p', -1);
    }
    return true;
  }, { alt: ['paragraph', 'reference', 'blockquote', 'list'] });
  md.renderer.rules.svg_block = (tokens, index, options, env) => {
    const token = tokens[index];
    return diagramPlaceholder('svg', token, env, token.meta.closed);
  };
}

export function diagramFence(token, env) {
  const language = token.info.trim().split(/\s+/)[0].toLowerCase();
  if (!renderers.has(language)) return null;
  // markdown-it includes the closing line in map but never in content.
  const [start, end] = token.map;
  const bodyLines = !token.content ? 0 : token.content.split('\n').length - Number(token.content.endsWith('\n'));
  const closed = end - start === bodyLines + 2;
  return diagramPlaceholder(language, token, env, closed);
}

function diagramPlaceholder(language, token, env, closed) {
  const end = token.map[1];
  const state = closed ? 'ready' : env.streaming && end >= env.lineCount ? 'loading' : 'incomplete';
  const index = env.diagrams.push({ language, source: token.content, state }) - 1;
  return `<div data-diagram="${index}"></div>\n`;
}

export async function renderDiagram(language, source) {
  if (!source.trim()) throw new Error('绘图代码为空');
  if (source.length > 200000) throw new Error('绘图代码过长');
  return renderers.get(language)(source);
}
