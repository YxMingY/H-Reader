import { computed, ref, watch } from 'vue';
import { preferences } from '../preferences.js';
import { readingTheme, readingThemes } from './useReadingTheme.js';

const key = 'hreader.pdfAppearance';
export const pdfAppearances = [
  { id: 'auto', label: '跟随主题' },
  { id: 'original', label: '原始颜色' },
  { id: 'dark', label: '深色纸张' },
];
const saved = preferences.getItem(key);
export const pdfAppearance = ref(pdfAppearances.find(item => item.id === saved)?.id ?? 'auto');
const temporary = ref(null);
const preferredPaper = computed(() => pdfAppearance.value === 'auto'
  ? readingThemes.find(theme => theme.id === readingTheme.value)?.paper ?? 'original'
  : pdfAppearance.value);
export const displayedPaper = computed(() => temporary.value ?? preferredPaper.value);

export function resetPaper() {
  temporary.value = null;
}

export function togglePaper() {
  if (temporary.value) return resetPaper();
  temporary.value = preferredPaper.value === 'original' ? 'dark' : 'original';
}

export const paperAction = computed(() => {
  if (temporary.value) return '恢复 PDF 页面设置';
  return preferredPaper.value === 'original' ? '临时使用深色纸张' : '临时查看 PDF 原色';
});
watch([readingTheme, pdfAppearance], resetPaper);
watch(pdfAppearance, value => preferences.setItem(key, value));
