import { watch } from 'vue';
import { currentTheme } from './useReadingTheme.js';
import { displayedPaper } from './usePdfAppearance.js';

// Install once in App setup. Teleported popups inherit the document palette.
export function useThemeSync({ System, Events }, doc = document) {
  const root = doc.documentElement;
  watch(displayedPaper, paper => {
    root.dataset.pdfPaper = paper;
  }, { immediate: true });

  watch(currentTheme, theme => {
    root.dataset.readingTheme = theme.id;
    root.dataset.scheme = theme.scheme;
    const windows = System.IsWindows();
    root.toggleAttribute('data-windows', windows);
    if (!windows) return;

    // Read after applying the selector, before post-flush Mermaid redraws.
    const style = doc.defaultView.getComputedStyle(root);
    Events.Emit('reader:window-theme', {
      dark: theme.scheme === 'dark',
      background: style.getPropertyValue('--reader-surface').trim(),
      text: style.getPropertyValue('--reader-ink').trim(),
    }).catch(error => console.warn('无法更新 Windows 标题栏', error));
  }, { immediate: true });
}
