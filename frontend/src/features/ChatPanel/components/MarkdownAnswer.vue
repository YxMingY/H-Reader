<script>
import { h } from 'vue';
import DiagramBlock from './DiagramBlock.vue';
import { markQuotes } from '../composables/inlineQuotes.js';
import { useTools } from '../composables/useTools.js';

const { renderMarkdown } = useTools();

// Reconcile the children of containers with diagrams. Ordinary blocks (including
// KaTeX and highlighted code) stay intact as markdown-it HTML.
function children(parent, diagrams) {
  return Array.from(parent.childNodes, node => {
    if (node.nodeType === 3) return node.data;
    if (node.nodeType !== 1) return null;
    if (node.hasAttribute('data-diagram')) {
      const index = node.dataset.diagram;
      return h(DiagramBlock, { key: index, ...diagrams[index] });
    }
    const attrs = Object.fromEntries(Array.from(node.attributes, a => [a.name, a.value]));
    if (node.querySelector('[data-diagram]')) return h(node.localName, attrs, children(node, diagrams));
    return h(node.localName, { ...attrs, innerHTML: node.innerHTML });
  });
}

export default {
  props: { content: String, streaming: Boolean, links: Array },
  setup(props) {
    return () => {
      const diagrams = [];
      const html = markQuotes(renderMarkdown(props.content, props.streaming, { copyCode: true, diagrams, scrollTables: true }), props.links);
      if (!diagrams.length) return h('div', { innerHTML: html });
      const template = document.createElement('template');
      template.innerHTML = html;
      return h('div', children(template.content, diagrams));
    };
  },
};
</script>

<style scoped>
:deep(.answer-table) {
  box-sizing: border-box;
  max-width: 100%;
  overflow-x: auto;
  overscroll-behavior-x: contain;
  margin-block: .75em;
  border: 1px solid var(--reader-line);
  border-radius: 8px;
}
:deep(.answer-table:first-child) { margin-top: 0; }
:deep(.answer-table:last-child) { margin-bottom: 0; }
:deep(.answer-table:focus-visible) { outline: 2px solid var(--reader-accent); }
:deep(.answer-table > table) {
  width: 100%;
  border-spacing: 0;
  text-align: left;
  line-height: 1.55;
  white-space: normal;
  font-variant-numeric: tabular-nums;
}
:deep(.answer-table :is(th, td)) {
  box-sizing: content-box;
  min-width: 3em;
  padding: 6px;
  vertical-align: top;
  overflow-wrap: anywhere;
  word-break: normal;
}
/* Leave room for labels in a two-column comparison without widening numeric tables. */
:deep(.answer-table :is(th, td):first-child:nth-last-child(2)) { min-width: 5em; }
:deep(.answer-table :is(th, td):nth-child(2):last-child) { min-width: 8em; }
:deep(.answer-table th) {
  text-align: inherit;
  text-wrap: balance;
  font-weight: 600;
  background: var(--reader-group);
}
:deep(.answer-table td) { border-top: 1px solid var(--reader-line); }
:deep(.answer-table :is(th, td) + :is(th, td)) { border-left: 1px solid var(--reader-line); }
</style>
