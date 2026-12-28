import { ref, watch } from 'vue';
import { pdfScreenshotRegions } from './pdfScreenshotRegions.js';

function draftTokens(draft) {
  const text = draft.text.trim() || (draft.imageCount > 0 ? '请解释图片' : '');
  let units = 0;
  for (const char of text) {
    const code = char.codePointAt(0);
    units += code >= 48 && code <= 57 ? 4 : code < 128 ? 3 : code > 65535 ? 30 : 12;
  }
  return Math.ceil(units / 12);
}

function sameContext(left, right) {
  return left && right && Object.keys(right).every(key => key === 'text' || left[key] === right[key]);
}

// Ignore stale replies when the draft, document or session changes.
export function useContextPreview(input, requestPreview) {
  const preview = ref(null);
  let confirmed = null;
  watch(input, (draft, _, onCleanup) => {
    // Anchor edits, tool changes and navigation need a fresh complete estimate.
    // Text edits can update the last confirmed estimate without dropping tools.
    if (confirmed && sameContext(confirmed.draft, draft) && !draft.sending) {
      const { breakdown, inputTokens } = confirmed.result;
      const oldDraft = breakdown?.draft ?? draftTokens(confirmed.draft);
      const nextDraft = draft.text === confirmed.draft.text ? oldDraft : draftTokens(draft);
      preview.value = {
        ...confirmed.result,
        ...(breakdown && { breakdown: { ...breakdown, draft: nextDraft } }),
        inputTokens: inputTokens + nextDraft - oldDraft,
      };
    } else {
      confirmed = null;
      preview.value = null;
    }
    if (!draft || draft.sending || !draft.sessionId) return;
    let current = true;
    const timer = setTimeout(async () => {
      try {
        if (!current) return;
        const imageRegions = pdfScreenshotRegions(draft.attachments || [], draft.documentId);
        const tree = { parentId: draft.parentId, replaceId: draft.replaceId, readingPage: draft.readingPage };
        const pdf = draft.scopeType === 'library' && draft.tools ? {
          ...tree, tools: true, vision: draft.vision,
        } : draft.documentId && (draft.tools || draft.anchors?.length || imageRegions.length || draft.readingPage) ? {
          ...tree,
          bookPath: draft.bookPath, documentId: draft.documentId,
          pageCount: Number(draft.reader.totalPages) || 0,
          tools: draft.tools, vision: draft.tools && draft.vision,
          anchors: draft.anchors || [], imageRegions,
        } : (draft.parentId || draft.readingPage ? tree : null);
        const result = await requestPreview(draft.scopeType, draft.bookPath, draft.sessionId,
          draft.text, draft.imageCount, pdf);
        if (current) {
          confirmed = { draft: { ...draft }, result };
          preview.value = result;
        }
      } catch {
        // Sending reports actionable errors; a failed preview must not reuse stale data.
      }
    }, 200);
    onCleanup(() => { current = false; clearTimeout(timer); });
  }, { immediate: true });
  return preview;
}
