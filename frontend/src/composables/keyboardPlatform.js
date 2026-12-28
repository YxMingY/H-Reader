export function isMacPlatform(platform = globalThis.navigator) {
  return /^mac/i.test(platform?.userAgentData?.platform || platform?.platform || '');
}

export function pdfMarkerShortcutLabel(platform) {
  return isMacPlatform(platform) ? 'Option' : 'Alt';
}
