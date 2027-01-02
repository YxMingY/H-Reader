<script setup>
defineProps({ name: { type: String, required: true } });
</script>

<template>
  <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor"
    stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
    <g v-if="name === 'copy'">
      <rect x="8" y="8" width="13" height="13" rx="2" />
      <path d="M5 16a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2" />
    </g>
    <path v-else-if="name === 'pin'" stroke="var(--reader-pin)"
      d="M14 3l7 7m-6-6-6 5-4 1 9 9 1-4 5-6M9.5 14.5 3 21" />
    <path v-else-if="name === 'marker-list'" d="M4 5h2m4 0h10M4 12h2m4 0h10M4 19h2m4 0h10" />
    <g v-else-if="name === 'highlight'" stroke="var(--reader-highlight-ink)">
      <rect x="1" y="8.5" width="22" height="7" rx="1.5" stroke="none" fill="var(--reader-highlight-fill)" />
      <path d="M4 5h14M4 12h16M4 19h10" />
    </g>
    <path v-else-if="name === 'add-note'" stroke="var(--reader-note)"
      d="M18 5V4a1 1 0 0 0-1-1H4a1 1 0 0 0-1 1v16a1 1 0 0 0 1 1h5M7 8h6M7 12h3M12 20l1-4 7-7 3 3-7 7zM18 11l3 3" />
    <g v-else-if="name === 'ask-in-place'" stroke="var(--reader-accent)">
      <path d="M21 11a7 7 0 0 1-7 7H9l-5 3v-5a7 7 0 0 1 5-12h5a7 7 0 0 1 7 7Z" />
      <path d="M10 9a2 2 0 0 1 4 0c0 1.5-2 1.5-2 3m0 2.5h.01" />
    </g>
    <path v-else-if="name === 'trash'" stroke="var(--reader-danger)"
      d="M4 6h16M9 6V3h6v3m3 0-1 15H7L6 6m4 4v7m4-7v7" />
    <g v-else-if="name === 'erase-highlight'">
      <path d="m4 13 9-9a2 2 0 0 1 3 0l4 4a2 2 0 0 1 0 3l-8 8H9l-5-4a1.4 1.4 0 0 1 0-2zm4-3 7 7" />
      <path d="M12 21h8" stroke="var(--reader-highlight-line)" stroke-width="2.5" />
    </g>
    <g v-else-if="name === 'sidebar-chat'">
      <rect x="2.5" y="4.5" width="19" height="15" rx="2.5" />
      <path d="M13 5v14M16 9h3M16 12h3M16 15h2M6 12h3m-1.5-1.5L9 12l-1.5 1.5" />
    </g>
  </svg>
</template>
