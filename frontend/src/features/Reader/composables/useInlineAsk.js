import { showNotice } from '../../../composables/useNotice.js';
import { pdfReadingMode, pdfToolLimit } from '../../../composables/usePdfReadingMode.js';
import { noticePdfMarkerShortcut } from './noticePdfMarkerShortcut.js';
import { pdfScreenshotRegions } from '../../ChatPanel/composables/pdfScreenshotRegions.js';
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue';
import { Events } from '@wailsio/runtime';
import { applyStreamChunks, createStreamEventBuffer, newStreamRequestID } from '../../ChatPanel/composables/streamChunks.js';
import { useChatInput } from '../../ChatPanel/composables/useChatInput';
import { listenForPdfTools } from './pdfToolEvents.js';
import { ChatService } from '../../../../bindings/hreader/services/chat';

export const defaultInlineQuestion = '这是什么意思';

export function useInlineAsk(bookPath, getPdfEvidence, revision = ref(0)) {
  const active = ref(null);
  const recoveredDrafts = ref([]);
  const unsaved = view => view?.question || view?.attachments.length || view?.processingPaste;
  const markers = ref([]);
  function updateQuestions(view) {
    if (view.version !== bookVersion) return;
    const marker = markers.value.find(item => item.id === view.id);
    if (marker) marker.questions = view.messages.filter(m => m.role === 'user').map(m => m.content);
  }
  let initialized = false;
  let refreshTail = Promise.resolve();
  const loadError = ref('');
  const sessions = new Map();
  const deletedIds = new Set();
  let bookVersion = 0;
  let nextViewKey = 0;
  const requests = new Map();
  const delayedRefresh = new Set();

  function cancelPendingRequests() {
    for (const { view } of requests.values()) void stop(view);
  }

  onBeforeUnmount(cancelPendingRequests);

  watch([bookPath, revision], async ([path]) => {
    cancelPendingRequests();
    const version = ++bookVersion;
    active.value = null;
    recoveredDrafts.value = [];
    initialized = false;
    refreshTail = Promise.resolve();
    markers.value = [];
    sessions.clear();
    deletedIds.clear();
    delayedRefresh.clear();
    loadError.value = '';
    if (!path) return;
    try {
      const saved = await ChatService.ListInlineConversations(path);
      if (version !== bookVersion || initialized) return;
      initialized = true;
      const known = new Map(saved.filter(marker => !deletedIds.has(marker.id)).map(marker => [marker.id, marker]));
      for (const marker of markers.value) known.set(marker.id, marker);
      markers.value = [...known.values()];
    } catch (error) {
      if (version === bookVersion && !initialized) loadError.value = `读取原地问标记失败：${error?.message || error}`;
    }
  }, { immediate: true });

  // Deferred replies and sync notices may target different markers. Apply both in order.
  function refreshSynchronized(ids) {
    const version = bookVersion;
    const refresh = refreshTail.then(() => {
      if (version === bookVersion) return refreshMarkers(ids, version);
    });
    refreshTail = refresh.catch(() => {});
    return refresh;
  }

  async function refreshMarkers(ids, version) {
    const path = bookPath.value;
    if (!path || ids?.length === 0) return;
    try {
      const stored = await ChatService.ListInlineConversations(path);
      if (bookVersion !== version || path !== bookPath.value) return;
      loadError.value = '';
      // A refresh can finish before the initial list. In that case seed all pages.
      const changed = initialized && ids != null ? ids : new Set([
        ...stored.map(marker => marker.id), ...markers.value.map(marker => marker.id), ...sessions.keys(),
      ]);
      initialized = true;
      for (const id of changed) {
        if (bookVersion !== version || path !== bookPath.value) return;
        const marker = stored.find(item => item.id === id);
        const view = sessions.get(id);
        if (view?.sending) {
          delayedRefresh.add(id);
          continue;
        }
        markers.value = markers.value.filter(item => item.id !== id);
        if (marker) {
          deletedIds.delete(id);
          markers.value.push(marker);
          if (view) await load(view, true);
          continue;
        }
        deletedIds.add(id);
        sessions.delete(id);
        if (unsaved(view)) {
          view.id = '';
          view.messages = [];
          view.loading = false;
          view.loaded = true;
          view.error = '原对话已被另一台设备删除，可以将草稿作为新对话发送。';
          recoveredDrafts.value.push(view);
        } else if (active.value === view) {
          active.value = null;
        }
      }
    } catch (error) {
      if (bookVersion !== version || path !== bookPath.value) return;
      loadError.value = `读取原地问标记失败：${error?.message || error}`;
      throw error;
    }
  }

  const markersByPage = computed(() => {
    const groups = new Map();
    for (const marker of markers.value) {
      if (!groups.has(marker.pageNum)) groups.set(marker.pageNum, []);
      groups.get(marker.pageNum).push(marker);
    }
    return groups;
  });

  function createView(anchor, id = '') {
    const sending = ref(false);
    const pasteFeedback = ref('');
    const { attachments, addAttachmentFromDataUrl, handlePaste, removeAttachment } = useChatInput(sending, pasteFeedback);
    const processingPaste = ref(false);

    async function pasteImage(event) {
      if (sending.value || processingPaste.value) {
        event.preventDefault();
        return;
      }
      processingPaste.value = true;
      try {
        await handlePaste(event);
      } finally {
        processingPaste.value = false;
      }
    }

    return reactive({
      key: ++nextViewKey, id, anchor, messages: [], question: '', error: '',
      path: bookPath.value, version: bookVersion,
      loadVersion: 0, loading: false, loaded: !id, sending, stopping: false,
      attachments, addAttachmentFromDataUrl, pasteImage, removeAttachment, pasteFeedback, processingPaste, pending: null,
    });
  }

  function openNew(anchor, quote, selection) {
    active.value = createView({ ...anchor, quote, selection });
  }

  async function openScreenshot(anchor, dataUrl, screenshotRegion) {
    const view = createView({ ...anchor, quote: '' });
    await view.addAttachmentFromDataUrl(dataUrl, { screenshotRegion });
    if (view.version === bookVersion) active.value = view;
  }

  async function load(view, retryOnFailure = false) {
    if (!retryOnFailure && (view.loading || view.loaded)) return;
    const id = view.id;
    const request = ++view.loadVersion;
    const current = () => request === view.loadVersion && sessions.get(id) === view;
    view.loading = true;
    view.error = '';
    try {
      const saved = await ChatService.LoadInlineConversation(view.path, id);
      if (!current()) return;
      view.anchor = saved.anchor;
      view.messages = saved.messages;
      updateQuestions(view);
      view.loaded = true;
    } catch (error) {
      if (!current()) return;
      view.error = `读取对话失败：${error?.message || error}`;
      if (retryOnFailure) throw error;
    } finally {
      if (current()) view.loading = false;
    }
  }

  function openSaved(marker) {
    if (deletedIds.has(marker.id)) return;
    let view = sessions.get(marker.id);
    if (!view) {
      const { id, pageNum, x, y } = marker;
      view = createView({ pageNum, x, y, quote: '' }, id);
      sessions.set(id, view);
    }
    active.value = view;
    void load(view);
  }

  async function retryDeferredSync() {
    const ids = [...delayedRefresh].filter(id => !sessions.get(id)?.sending);
    if (!ids.length) return;
    ids.forEach(id => delayedRefresh.delete(id));
    const version = bookVersion;
    try {
      await refreshSynchronized(ids);
    } catch (error) {
      if (bookVersion === version) ids.forEach(id => delayedRefresh.add(id));
      throw error;
    }
  }

  function finish(attempt) {
    const { view } = attempt;
    if (requests.get(view.key) !== attempt) return;
    requests.delete(view.key);
    for (const dispose of attempt.disposers) dispose();
    const content = view.pending?.answer.content;
    if ((view.stopping || view.error) && /(?:`{3,}|~{3,})\s*(svg|mermaid)\b/i.test(content)) {
      view.interrupted = { role: 'assistant', content };
    }
    view.pending = null;
    view.stopping = false;
    view.sending = false;
    if (delayedRefresh.has(view.id)) void retryDeferredSync().catch(() => {});
  }

  async function start(attempt, attachments, question, readingMode, reuseContext) {
    const { view, requestID, disposers } = attempt;
    if (!view.id) {
      const created = await ChatService.CreateInlineConversation(view.path, view.anchor);
      view.id = created.id;
      if (view.version === bookVersion) {
        forgetDraft(view);
        sessions.set(view.id, view);
        markers.value = [...markers.value, { id: view.id, ...created.anchor }];
        noticePdfMarkerShortcut();
      }
    }
    if (view.stopping || view.version !== bookVersion) return false;

    const images = attachments.map(image => image.compressedDataUrl);
    const acceptEvent = createStreamEventBuffer();
    const onCurrent = (handler) => ({ data }) => {
      if (requests.get(view.key) === attempt) handler(data);
    };
    view.pending = {
      question: { role: 'user', content: question, attachments: images },
      answer: { role: 'assistant', content: '', status: '正在等待模型响应', streaming: true },
    };
    disposers.push(
      Events.On(`inline_chat_chunk:${requestID}`, onCurrent(data => {
        if (!view.stopping) applyStreamChunks(view.pending.answer, acceptEvent(data));
      })),
      Events.On(`inline_chat_done:${requestID}`, onCurrent(updated => {
        view.messages = updated.messages;
        updateQuestions(view);
        if (!reuseContext) {
          view.question = '';
          view.attachments = [];
        }
        finish(attempt);
      })),
      Events.On(`inline_chat_error:${requestID}`, onCurrent(error => {
        view.error = `原地问失败：${error}`;
        finish(attempt);
      })),
    );
    let pdf = null;
    const tools = readingMode !== 'disabled';
    const evidence = reuseContext ? null : getPdfEvidence();
    const imageRegions = evidence ? pdfScreenshotRegions(attachments, evidence.documentId()) : [];
    if (evidence && (tools || view.anchor.selection || imageRegions.length)) {
      const context = evidence.inlinePdfContext(view.anchor, view.path);
      const controller = new AbortController();
      const stopListening = listenForPdfTools({
        requestID, documentId: context.documentId, bookPath: view.path,
        execute: evidence.executeTool, signal: controller.signal,
      });
      disposers.push(() => {
        controller.abort();
        stopListening();
      });
      pdf = { ...context, imageRegions, maxCalls: pdfToolLimit.value, tools, vision: readingMode === 'images' };
    }
    await ChatService.StartInlineQuestion(view.path, view.id, question, images, requestID, pdf);
    return true;
  }

  async function rollbackInline(view, edit) {
    if (view.loading || view.sending || !view.loaded || view.processingPaste || deletedIds.has(view.id)) return;
    const n = view.messages.length;
    const question = view.messages[n - 2];
    if (question?.role !== 'user' || view.messages[n - 1]?.role !== 'assistant') return;
    if (edit && unsaved(view)) {
      showNotice('请先处理输入框中的草稿');
      return;
    }
    view.loading = true;
    view.error = '';
    try {
      const saved = await ChatService.RollbackInlineRound(view.path, view.id, n, view.messages[n - 1].created_at);
      view.messages = saved.messages;
      updateQuestions(view);
      if (edit) {
        view.question = question.content;
        view.attachments = (question.attachments || []).map((compressedDataUrl, index) => ({
          id: 'restored-' + index, compressedDataUrl,
        }));
      }
    } catch (error) {
      view.error = '回滚失败：' + (error?.message || error);
    } finally {
      view.loading = false;
    }
  }

  async function send(view, reuseContext = false) {
    if (view.loading || view.sending || view.processingPaste || !view.loaded || deletedIds.has(view.id)) return;
    if (reuseContext && !view.messages.at(-1)?.answerStatus) return;
    const attachments = reuseContext ? [] : [...view.attachments];
    const question = reuseContext
      ? '请从上一条回答中断的位置继续，沿用已有的 PDF 资料和引用编号。'
      : view.question.trim() || defaultInlineQuestion;
    view.interrupted = null;
    view.sending = true;
    view.error = '';
    view.pasteFeedback = '';
    const attempt = { view, requestID: newStreamRequestID(), disposers: [] };
    requests.set(view.key, attempt);
    attempt.started = start(attempt, attachments, question, pdfReadingMode.value, reuseContext);
    try {
      if (!await attempt.started && !view.stopping) finish(attempt);
    } catch (error) {
      if (requests.get(view.key) !== attempt) return;
      view.error = `原地问失败：${error?.message || error}`;
      finish(attempt);
    }
  }

  async function stop(view) {
    const attempt = requests.get(view.key);
    if (!attempt || view.stopping) return;
    view.stopping = true;
    try {
      const started = await attempt.started;
      if (requests.get(view.key) !== attempt) return;
      if (!started || await ChatService.CancelChatQuestion(attempt.requestID)) finish(attempt);
    } catch (error) {
      if (requests.get(view.key) === attempt) view.error = `停止失败：${error?.message || error}`;
    } finally {
      if (requests.get(view.key) === attempt) view.stopping = false;
    }
  }

  async function toggleUnderline(view) {
    if (!view?.id || !view.loaded || view.savingUnderline) return;
    const hidden = !view.anchor.underlineHidden;
    view.savingUnderline = true;
    try {
      await ChatService.SetInlineUnderlineHidden(view.path, view.id, hidden);
      if (view.version !== bookVersion || deletedIds.has(view.id)) return;
      view.anchor.underlineHidden = hidden;
      markers.value = markers.value.map(marker =>
        marker.id === view.id ? { ...marker, underlineHidden: hidden } : marker);
    } catch (error) {
      if (view.version === bookVersion) showNotice(`保存下划线状态失败：${error?.message || error}`);
    } finally {
      view.savingUnderline = false;
    }
  }

  async function remove(marker) {
    const path = bookPath.value;
    const version = bookVersion;
    await ChatService.DeleteInlineConversation(path, marker.id);
    if (version !== bookVersion || path !== bookPath.value) return false;
    deletedIds.add(marker.id);
    sessions.delete(marker.id);
    markers.value = markers.value.filter(item => item.id !== marker.id);
    if (active.value?.id === marker.id) close();
    return true;
  }

  function restoreDraft(view) {
    if (!active.value && recoveredDrafts.value.includes(view)) active.value = view;
  }

  function forgetDraft(view) {
    const index = recoveredDrafts.value.indexOf(view);
    if (index >= 0) recoveredDrafts.value.splice(index, 1);
  }

  function close() {
    if (!unsaved(active.value) && !active.value?.sending) forgetDraft(active.value);
    active.value = null;
  }

  function hasPendingInlineWork() {
    return requests.size > 0 || recoveredDrafts.value.some(unsaved) || unsaved(active.value) || [...sessions.values()].some(unsaved);
  }

  return { rollbackInline, hasPendingInlineWork, recoveredDrafts, restoreDraft, active, markers, markersByPage, toggleUnderline, loadError, openNew, openScreenshot, openSaved, close, send, stop, load, remove, refreshSynchronized, retryDeferredSync };
}
