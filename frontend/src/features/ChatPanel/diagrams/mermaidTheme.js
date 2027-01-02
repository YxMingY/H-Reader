// Sandboxed Mermaid cannot inherit the host page's custom properties.
export function mermaidTheme(style) {
  const color = name => style.getPropertyValue('--reader-' + name).trim();
  const background = color('surface');
  const ink = color('ink');
  const line = color('muted');
  const accent = color('accent');
  return {
    darkMode: style.colorScheme === 'dark',
    background,
    primaryColor: color('tint'),
    secondaryColor: color('group'),
    tertiaryColor: background,
    primaryBorderColor: accent,
    secondaryBorderColor: accent,
    tertiaryBorderColor: accent,
    primaryTextColor: ink,
    secondaryTextColor: ink,
    tertiaryTextColor: ink,
    textColor: ink,
    lineColor: line,
    defaultLinkColor: line,
    arrowheadColor: line,
    edgeLabelBackground: background,
    signalColor: line,
    signalTextColor: ink,
    noteBkgColor: color('tint'),
    noteTextColor: ink,
    noteBorderColor: accent,
  };
}
