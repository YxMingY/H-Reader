import library from 'mermaid/dist/mermaid.min.js?raw';
import { mermaidTheme } from './mermaidTheme.js';
import { validateSvg } from './svg.js';

// This code and the locally bundled library are the only scripts in srcdoc.
// Diagram text crosses a private port as data, never as HTML or script.
const bootstrap = `
  window.onmessage = async event => {
    if (event.source !== parent || !event.ports.length) return;
    const port = event.ports[0];
    try {
      const { source, themeVariables } = event.data;
      mermaid.initialize({
        theme: 'base', themeVariables,
        startOnLoad: false, securityLevel: 'strict', suppressErrorRendering: true,
        htmlLabels: false, flowchart: { htmlLabels: false, wrappingWidth: 340 },
        maxEdges: 500, maxTextSize: 50000,
        secure: ['secure', 'securityLevel', 'startOnLoad', 'suppressErrorRendering',
          'maxEdges', 'maxTextSize', 'htmlLabels', 'dompurifyConfig', 'themeCSS', 'theme', 'themeVariables',
          'fontFamily', 'altFontFamily', 'legacyMathML', 'forceLegacyMathML']
      });
      const result = await mermaid.render('diagram', source);
      port.postMessage(result.svg);
    } catch {
      port.postMessage(null);
    }
  };
`;

function layout(source, themeVariables) {
  return new Promise((resolve, reject) => {
    const frame = document.createElement('iframe');
    frame.setAttribute('sandbox', 'allow-scripts');
    frame.setAttribute('aria-hidden', 'true');
    frame.tabIndex = -1;
    frame.style.cssText = 'position:fixed;left:-100000px;top:0;width:1200px;height:900px;visibility:hidden';
    const nonce = Array.from(crypto.getRandomValues(new Uint32Array(4))).join('-');
    const policy = `default-src 'none'; script-src 'nonce-${nonce}'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'`;
    const { port1, port2 } = new MessageChannel();
    const timeout = setTimeout(() => finish(null, 'Mermaid 绘制超时'), 15000);
    function finish(svg, error = 'Mermaid 绘制失败，请检查语法或图形内容') {
      clearTimeout(timeout);
      port1.close();
      frame.remove();
      if (typeof svg === 'string' && svg.length) resolve(svg);
      else reject(new Error(error));
    }
    port1.onmessage = event => finish(event.data);
    frame.onerror = () => finish(null);
    frame.onload = () => {
      frame.onload = null;
      frame.contentWindow.postMessage({ source, themeVariables }, '*', [port2]);
    };
    frame.srcdoc = `<!doctype html><meta charset="utf-8">
      <meta http-equiv="Content-Security-Policy" content="${policy}">
      <body><script nonce="${nonce}">${library.replace(/<\/script/gi, '<\\/script')}</script>
      <script nonce="${nonce}">${bootstrap}</script></body>`;
    document.body.append(frame);
  });
}

// Bound peak memory when opening a history containing many diagrams.
let queue = Promise.resolve();
export async function renderMermaid(source) {
  if (source.length > 50000) throw new Error('Mermaid 源码过长');
  const theme = mermaidTheme(getComputedStyle(document.documentElement));
  const pending = queue.then(() => layout(source, theme));
  queue = pending.then(() => {}, () => {});
  return { ...validateSvg(await pending, true), background: theme.background };
}
