import assert from 'node:assert/strict';
import test from 'node:test';
import { pdfMarkerShortcutLabel } from './keyboardPlatform.js';

for (const [name, platform, marker] of [
  ['macOS WebKit', { platform: 'MacIntel' }, 'Option'],
  ['Windows WebView', { userAgentData: { platform: 'Windows' }, platform: 'Win32' }, 'Alt'],
  ['Linux WebKit', { platform: 'Linux x86_64' }, 'Alt'],
]) {
  test(`shows only the current platform keys on ${name}`, () => {
    assert.equal(pdfMarkerShortcutLabel(platform), marker);
  });
}
