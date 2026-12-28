import { effectScope, shallowRef } from 'vue';
import { Events } from '@wailsio/runtime';
import { ChatService } from '../../bindings/hreader/services/chat';
import { usePdfEvidence } from '../features/Reader/composables/usePdfEvidence.js';

// Documents belong to one turn. Never mount a Reader or register progress listeners.
export function listenForShelfTools(requestID, signal) {
  const pool = new Map();
  function dispose(id) {
    const entry = pool.get(id);
    if (!entry) return;
    pool.delete(id);
    entry.scope.stop();
    void entry.task.destroy().catch(() => {});
  }
  async function acquire(id, callId) {
    let entry = pool.get(id);
    if (entry) {
      pool.delete(id);
      pool.set(id, entry);
      return entry;
    }
    const [encoded, pdf] = await Promise.all([
      ChatService.LoadShelfPDF(requestID, callId), import('pdfjs-dist'),
    ]);
    signal.throwIfAborted();
    if (pool.size >= 2) dispose(pool.keys().next().value);
    pdf.GlobalWorkerOptions.workerSrc = '/pdf.worker.min.js';
    const data = Uint8Array.from(atob(encoded), c => c.charCodeAt(0));
    const task = pdf.getDocument({ data, isEvalSupported: false });
    entry = { task, scope: effectScope(true) };
    pool.set(id, entry);
    const doc = await task.promise;
    signal.throwIfAborted();
    entry.evidence = entry.scope.run(() => usePdfEvidence({
      pdfDoc: shallowRef(doc), bookPath: shallowRef(id),
    }));
    entry.pageCount = doc.numPages;
    return entry;
  }
  const off = Events.On(`chat_pdf_tool_request:${requestID}`, async ({ data }) => {
    if (signal.aborted || data?.requestId !== requestID) return;
    const { documentId, callId } = data;
    const result = { requestId: requestID, documentId, callId, sources: [] };
    try {
      const { evidence, pageCount } = await acquire(documentId, callId);
      const fingerprint = evidence.documentId();
      const response = await evidence.executeTool({ ...data, documentId: fingerprint }, documentId, signal);
      Object.assign(result, response, { fingerprint, pageCount });
    } catch {
      dispose(documentId);
      result.error = 'UNAVAILABLE';
    }
    if (!signal.aborted) await ChatService.SubmitPdfToolResult(result).catch(console.error);
  });
  return () => {
    off();
    for (const id of pool.keys()) dispose(id);
  };
}
