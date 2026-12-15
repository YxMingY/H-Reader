import { noticePdfMarkerShortcut } from './noticePdfMarkerShortcut.js';
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { NoteService } from '../../../../bindings/hreader/services/book';

export function useNotes(bookPath, revision = ref(0)) {
  const notes = ref([]);
  const editing = ref(null);
  const saving = ref(false);
  const saveError = ref('');
  const loadError = ref('');
  let loadPromise;
  let savePromise;

  let loadVersion = 0;
  onBeforeUnmount(() => { ++loadVersion; });

  function refreshNotes() {
    const path = bookPath.value;
    const version = ++loadVersion;
    const isCurrent = () => version === loadVersion && path === bookPath.value;
    loadError.value = '';
    const request = path ? NoteService.GetNotesAtRevisions(path).then(result => {
      if (!isCurrent()) return;
      notes.value = result;
      const current = editing.value;
      if (current && !current.isNew && !result.some(note => note.id === current.note.id && note.revision === current.note.revision)) {
        current.conflicted = true;
        saveError.value = '这条笔记已被另一台设备修改或删除。可以另存当前草稿。';
      }
    }).catch(error => {
      if (!isCurrent()) return;
      loadError.value = `读取笔记失败：${error?.message || error}`;
      throw error;
    }) : Promise.resolve();
    // Local edits still use optimistic revision checks after a failed refresh.
    loadPromise = request.catch(() => {});
    return request;
  }

  watch([bookPath, revision], ([path], previous) => {
    if (path !== previous?.[0]) notes.value = [];
    void refreshNotes().catch(() => {});
  }, { immediate: true });

  const notesByPage = computed(() => {
    const groups = new Map();
    const current = editing.value;
    const entries = current && !notes.value.some(note => note.id === current.note.id)
      ? [...notes.value, current.note] : notes.value;
    for (const note of entries) {
      if (!groups.has(note.pageNum)) groups.set(note.pageNum, []);
      groups.get(note.pageNum).push(note);
    }
    return groups;
  });

  function flushNote() {
    if (savePromise) return savePromise;
    const current = editing.value;
    if (!current) return Promise.resolve(true);
    if (current.conflicted) return Promise.resolve(false);

    if ((current.isNew && !current.text.trim()) ||
        (!current.isNew && current.text === current.note.text)) {
      editing.value = null;
      return Promise.resolve(true);
    }

    saving.value = true;
    saveError.value = '';
    savePromise = (async () => {
      await loadPromise;
      try {
        const saved = await NoteService.SaveNoteAtRevision(current.path, { ...current.note, text: current.text }, current.note.revision || '');
        if (current.path === bookPath.value) {
          notes.value = [...notes.value.filter(note => note.id !== saved.id), saved];
          if (current.isNew) noticePdfMarkerShortcut();
        }
        if (editing.value === current) editing.value = null;
        return true;
      } catch (error) {
        if (String(error?.message || error).includes('该记录已在另一处修改')) {
          current.conflicted = true;
          saveError.value = '这条笔记已被另一台设备修改或删除。可以另存当前草稿。';
        } else {
          saveError.value = `保存笔记失败：${error?.message || error}`;
        }
        return false;
      }
    })().finally(() => {
      saving.value = false;
      savePromise = null;
    });
    return savePromise;
  }

  async function editNote(note, isNew = false) {
    if (editing.value?.note.id === note.id) return true;
    const path = bookPath.value;
    if (!path || !await flushNote() || path !== bookPath.value) return false;
    saveError.value = '';
    editing.value = { path, note, text: note.text, isNew };
    return true;
  }

  const newNoteID = () => crypto.randomUUID?.() ?? Array.from(crypto.getRandomValues(new Uint32Array(4))).join('-');

  function saveNoteCopy() {
    const current = editing.value;
    if (!current?.conflicted || !current.text.trim()) return;
    editing.value = {
      path: current.path, isNew: true, text: current.text,
      note: { ...current.note, id: newNoteID(), revision: '', inlineConversationId: '', createdAt: 0, updatedAt: 0 },
    };
    void flushNote();
  }

  function addNote(anchor, quote = '', { text = '', inlineConversationId = '' } = {}) {
    const id = newNoteID();
    return editNote({ ...anchor, id, text, quote, inlineConversationId, createdAt: 0, updatedAt: 0 }, true);
  }

  async function removeNote(note) {
    const path = bookPath.value;
    if (!path) return;
    if (editing.value?.note.id === note.id) {
      await savePromise;
      if (editing.value?.note.id === note.id && editing.value.isNew) {
        editing.value = null;
        return;
      }
    }
    await loadPromise;
    await NoteService.RemoveNote(path, note.id);
    if (path === bookPath.value) {
      notes.value = notes.value.filter(item => item.id !== note.id);
      if (editing.value?.note.id === note.id) editing.value = null;
    }
  }

  async function detachInlineNoteLinks(id) {
    const path = bookPath.value;
    await loadPromise;
    if (path !== bookPath.value) return;
    notes.value = notes.value.map(note => note.inlineConversationId === id
      ? { ...note, inlineConversationId: '' }
      : note);
    if (editing.value?.note.inlineConversationId === id) {
      editing.value.note = { ...editing.value.note, inlineConversationId: '' };
    }
  }

  function saveOnOutsideClick(event) {
    if (editing.value && !event.target.closest?.('.pdf-note-editor, .pdf-note-marker[data-note-editing]')) void flushNote();
  }

  onMounted(() => document.addEventListener('pointerdown', saveOnOutsideClick, true));
  onBeforeUnmount(() => document.removeEventListener('pointerdown', saveOnOutsideClick, true));

  return { notes, notesByPage, editing, saving, saveError, loadError, addNote, editNote, removeNote, flushNote, saveNoteCopy, detachInlineNoteLinks, refreshNotes };
}
