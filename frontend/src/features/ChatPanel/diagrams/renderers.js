const renderers = new Map([
  ['svg', async source => (await import('./svg.js')).validateSvg(source)],
  ['mermaid', async source => (await import('./mermaid.js')).renderMermaid(source)],
]);

export function diagramFence(token, env) {
  const language = token.info.trim().split(/\s+/)[0].toLowerCase();
  if (!renderers.has(language)) return null;
  // markdown-it includes the closing line in map but never in content.
  const [start, end] = token.map;
  const bodyLines = !token.content ? 0 : token.content.split('\n').length - Number(token.content.endsWith('\n'));
  const closed = end - start === bodyLines + 2;
  const state = closed ? 'ready' : env.streaming && end >= env.lineCount ? 'loading' : 'incomplete';
  const index = env.diagrams.push({ language, source: token.content, state }) - 1;
  return `<div data-diagram="${index}"></div>\n`;
}

export async function renderDiagram(language, source) {
  if (!source.trim()) throw new Error('绘图代码为空');
  if (source.length > 200000) throw new Error('绘图代码过长');
  return renderers.get(language)(source);
}
