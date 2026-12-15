import { ref, watch } from 'vue';
import { preferences } from '../preferences.js';

const key = 'hreader.readingTheme';
export const readingThemes = [
  { id: 'mist', label: '雾蓝' },
  { id: 'sand', label: '暖砂' },
];

const saved = preferences.getItem(key);
export const readingTheme = ref(readingThemes.find(theme => theme.id === saved)?.id ?? 'mist');

watch(readingTheme, value => preferences.setItem(key, value));
