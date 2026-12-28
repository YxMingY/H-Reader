const namespace = 'http://www.w3.org/2000/svg';
const elements = new Set(('svg g defs title desc path line rect circle ellipse polygon polyline text tspan ' +
  'marker linearGradient radialGradient stop clipPath mask pattern textPath style symbol use ' +
  'switch view filter feDropShadow feGaussianBlur feOffset feFlood feBlend feComposite ' +
  'feColorMatrix feMerge feMergeNode feComponentTransfer feFuncA feFuncR feFuncG feFuncB').split(' '));
const localReference = /^#[^\s"'()<>]+$/u;
const cssAttributes = /^(style|fill|stroke|filter|clip-path|mask|marker(-start|-mid|-end)?|cursor|color-profile|background(-image)?)$/i;

function checkCss(value, generated) {
  // Check decoded tokens so comments and escapes cannot disguise a remote URL.
  const css = value.replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/\\([\da-f]{1,6})\s?|\\([^\n\r])/gi, (_, hex, char) =>
      hex ? String.fromCodePoint(Math.min(parseInt(hex, 16), 0x10ffff)) : char)
    .replace(/url\(\s*(['"]?)#[^\s"'()<>]+\1\s*\)/gi, '');
  const plain = generated ? css.replace(/@(?:-webkit-)?keyframes\b/gi, '') : css;
  if (/url\s*\(|@|expression\s*\(|image(-set)?\s*\(|javascript\s*:|\\/i.test(plain)) {
    throw new Error('图中包含外部资源或不安全样式');
  }
}

function parseSvg(source) {
  if (/<!DOCTYPE|<!ENTITY|<\?(?!xml\s)/i.test(source)) throw new Error('不支持 XML 指令或实体');
  // Only repair missing declarations on the root. Never replace explicit namespaces.
  const normalized = source.trim().replace(/^((?:(?:<\?xml\s[^?]*\?>|<!--[\s\S]*?-->)\s*)*<svg)(?=[\s/>])([^>]*)>/,
    (_, start, attrs) => {
      const xmlns = /\sxmlns\s*=/.test(attrs) ? '' : ` xmlns="${namespace}"`;
      const xlink = /\bxlink:href\s*=/.test(source) && !/\sxmlns:xlink\s*=/.test(attrs)
        ? ' xmlns:xlink="http://www.w3.org/1999/xlink"' : '';
      return start + xmlns + xlink + attrs + '>';
    });
  const doc = new DOMParser().parseFromString(normalized, 'image/svg+xml');
  const root = doc.documentElement;
  if (doc.querySelector('parsererror') || root.localName !== 'svg' || root.namespaceURI !== namespace) {
    throw new Error('SVG 格式错误，请检查标签和 xmlns');
  }
  return doc;
}

function viewBox(root) {
  const value = root.getAttribute('viewBox') ?? root.getAttribute('viewbox');
  const dimension = key => Number(root.getAttribute(key)?.trim().replace(/px$/i, ''));
  const box = value ? value.trim().split(/[\s,]+/).map(Number) :
    [0, 0, dimension('width'), dimension('height')];
  if (box.length !== 4 || !box.every(Number.isFinite) || box[2] <= 0 || box[3] <= 0) {
    throw new Error('SVG 需要有效的 viewBox 或明确的宽高');
  }
  root.removeAttribute('viewbox');
  root.setAttribute('viewBox', box.join(' '));
  return box;
}

function checkAttributes(el, generated) {
  for (const attr of Array.from(el.attributes)) {
    if (attr.namespaceURI === 'http://www.w3.org/2000/xmlns/') continue;
    const key = attr.localName;
    if (/^(on|base$|src$)/i.test(key)) throw new Error('图中包含事件或外部引用');
    if (/^href$/i.test(key) && !localReference.test(attr.value)) {
      throw new Error('仅支持图内引用');
    }
    if (cssAttributes.test(key)) checkCss(attr.value, generated);
  }
}

export function validateSvg(source, generated = false) {
  const doc = parseSvg(source);
  const root = doc.documentElement;
  const box = viewBox(root);
  if (doc.querySelectorAll('*').length > 6000) throw new Error('图形过于复杂');

  // Preserve link labels but never make the static picture interactive.
  for (const link of doc.querySelectorAll('a')) link.replaceWith(...Array.from(link.childNodes));
  for (const meta of doc.querySelectorAll('metadata')) meta.remove();
  for (const filter of doc.querySelectorAll('filter')) {
    // Unsupported or expensive decorative filters can be omitted without losing the drawing.
    const parts = Array.from(filter.querySelectorAll('*'));
    if (parts.length > 16 || parts.some(part => !elements.has(part.localName) ||
        part.getAttribute('stdDeviation')?.split(/[\s,]+/).some(n => !(Number(n) >= 0 && Number(n) <= 32)))) {
      filter.remove();
    }
  }
  for (const el of doc.querySelectorAll('*')) {
    if (el.namespaceURI !== namespace || !elements.has(el.localName)) {
      throw new Error('图中包含不支持或不安全的元素 ' + el.localName.slice(0, 32));
    }
    if (el.localName === 'style') checkCss(el.textContent, generated);
    checkAttributes(el, generated);
  }
  root.style.removeProperty('width');
  root.style.removeProperty('height');
  root.style.removeProperty('max-width');
  const longest = Math.max(box[2], box[3]);
  const width = Math.max(1, Math.round(box[2] / longest * 2400));
  const height = Math.max(1, Math.round(box[3] / longest * 2400));
  root.setAttribute('width', width);
  root.setAttribute('height', height);
  return { svg: new XMLSerializer().serializeToString(root), width, height };
}
