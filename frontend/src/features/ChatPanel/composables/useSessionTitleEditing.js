import { nextTick, ref } from 'vue';

export function branchSuffix(number) {
  if (!number) return '';
  return number > 1 ? '（分支 ' + number + '）' : '（分支）';
}

export function useSessionTitleEditing(getTitle, saveTitle) {
  const editingSessionId = ref('');
  const titleDraft = ref('');
  let input;

  function setTitleInput(sessionId, element) {
    if (editingSessionId.value === sessionId) input = element;
  }

  async function startEditing(sessionId) {
    if (!sessionId) return;
    editingSessionId.value = sessionId;
    titleDraft.value = getTitle(sessionId);
    await nextTick();
    if (editingSessionId.value !== sessionId) return;
    input?.focus();
    input?.select();
  }

  function cancelEditing() {
    editingSessionId.value = '';
    titleDraft.value = '';
    input = null;
  }

  function finishEditing(sessionId) {
    if (!sessionId || editingSessionId.value !== sessionId) return;
    const title = titleDraft.value.trim();
    cancelEditing();
    if (title && title !== getTitle(sessionId)) saveTitle(sessionId, title);
  }

  function handleTitleKey(event, sessionId) {
    if (editingSessionId.value !== sessionId || event.isComposing || event.keyCode === 229) return;
    if (event.key === 'Escape') {
      event.stopPropagation();
      cancelEditing();
    } else if (event.key === 'Enter') {
      event.preventDefault();
      finishEditing(sessionId);
    }
  }

  return { editingSessionId, titleDraft, setTitleInput, startEditing, cancelEditing, finishEditing, handleTitleKey };
}
