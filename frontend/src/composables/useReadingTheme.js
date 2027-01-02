import { computed, ref, watch } from 'vue';
import { preferences } from '../preferences.js';
import { themeFor } from '../styles/themes.js';

const key = 'hreader.readingTheme';
export const readingTheme = ref(themeFor(preferences.getItem(key)).id);
export const currentTheme = computed(() => themeFor(readingTheme.value));

watch(readingTheme, value => preferences.setItem(key, value));
