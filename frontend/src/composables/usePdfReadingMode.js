import { preferences } from '../preferences.js';
import { computed, ref, watch } from 'vue';

const storageKey = 'hreader.pdfReadingMode';
export function savedPdfReadingMode() {
  const saved = preferences.getItem(storageKey);
  return saved === 'disabled' || saved === 'images' ? saved : 'allowed';
}

export const pdfReadingMode = ref(savedPdfReadingMode());
export const pdfToolsEnabled = computed(() => pdfReadingMode.value !== 'disabled');
export const pdfVisionEnabled = computed(() => pdfReadingMode.value === 'images');

watch(pdfReadingMode, mode => {
  preferences.setItem(storageKey, mode);
});

const limitKey = 'hreader.pdfToolLimit';
export const pdfToolLimits = [20, 50, 100, 200];
export function savedPdfToolLimit() {
  const limit = Number(preferences.getItem(limitKey));
  return pdfToolLimits.includes(limit) ? limit : 50;
}
export const pdfToolLimit = ref(savedPdfToolLimit());
watch(pdfToolLimit, value => preferences.setItem(limitKey, String(value)));
