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
      const html = markQuotes(renderMarkdown(props.content, props.streaming, { copyCode: true, diagrams }), props.links);
      if (!diagrams.length) return h('div', { innerHTML: html });
      const template = document.createElement('template');
      template.innerHTML = html;
      return h('div', children(template.content, diagrams));
    };
  },
};
</script>
