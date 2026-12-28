// Keep only a prefix ending after a complete drawable. This is not a sanitizer:
// the resulting document must still pass the same XML and SVG checks as a final image.
const drawable = /^(?:path|line|rect|circle|ellipse|polygon|polyline|text|use)$/;
const container = /^(?:svg|g|switch|a)$/;

export function svgPreview(source) {
  if (!source || source.length > 200000) return '';
  const stack = [];
  let end = 0;
  let suffix = '';
  let pos = 0;
  while ((pos = source.indexOf('<', pos)) !== -1) {
    const separator = source.startsWith('<!--', pos) ? '-->' :
      source.startsWith('<![CDATA[', pos) ? ']]>' : source.startsWith('<?', pos) ? '?>' : '';
    if (separator) {
      const stop = source.indexOf(separator, pos + 2);
      if (stop < 0) break;
      pos = stop + separator.length;
      continue;
    }
    // A '>' inside a quoted attribute is data, not the end of a tag.
    const start = pos++;
    let quote = '';
    for (; pos < source.length; pos++) {
      const char = source[pos];
      if (quote) {
        if (char === quote) quote = '';
      } else if (char === '"' || char === "'") quote = char;
      else if (char === '>') break;
    }
    if (pos === source.length) break;
    const tag = source.slice(start, ++pos);
    const name = /^<\/?([\w:.-]+)/.exec(tag)?.[1];
    if (!name || stack.length > 128) break;
    if (tag.startsWith('</')) {
      if (stack.pop() !== name || !stack.length) break;
    } else if (!tag.endsWith('/>')) {
      stack.push(name);
      continue;
    }
    if (drawable.test(name) && stack[0] === 'svg' && stack.every(item => container.test(item))) {
      end = pos;
      suffix = stack.slice().reverse().map(item => '</' + item + '>').join('');
    }
  }
  return end ? source.slice(0, end) + suffix : '';
}
