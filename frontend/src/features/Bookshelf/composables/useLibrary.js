import { onBeforeUnmount, onMounted, ref } from 'vue';

// Keep the existing bookshelf contract while saving each source independently.
export function useLibrary(bookService) {
  const initialized = ref(false);
  const showOnboarding = ref(false);
  const libraries = ref([]);
  const activeLibrary = ref(null);
  const onboardingZotero = ref('');
  const scanDir = ref('');
  const books = ref([]);
  const directories = ref([]);
  async function scan(path) {
    if (bookService.ScanShelf) return bookService.ScanShelf(path);
    return { books: await bookService.ScanBooks(path) || [], directories: [] };
  }
  const hasZotero = ref(false);
  const zoteroMode = ref(false);
  const zoteroLibrary = ref(null);
  const zoteroError = ref('');
  const loading = ref(false);
  const zoteroLoading = ref(false);
  const sourceBusy = ref(false);
  const sourceError = ref('');
  let lastID = '';
  let request = 0;
  let modeRequest = 0;
  let disposed = false;
  const message = error => error?.message || String(error);

  async function changeSource(action) {
    if (sourceBusy.value || disposed) return;
    sourceBusy.value = true;
    sourceError.value = '';
    try {
      return await action();
    } catch (error) {
      sourceError.value = message(error);
    } finally {
      sourceBusy.value = false;
    }
  }

  function closeLibrary() {
    if (sourceBusy.value) return;
    ++request;
    ++modeRequest;
    activeLibrary.value = null;
    scanDir.value = '';
    books.value = [];
    directories.value = [];
    hasZotero.value = false;
    zoteroMode.value = false;
    zoteroLibrary.value = null;
    zoteroError.value = '';
    loading.value = false;
    zoteroLoading.value = false;
  }

  async function remember(entry) {
    if (lastID === entry.id) return;
    sourceBusy.value = true;
    try {
      await bookService.RememberLibrary(entry.id);
      lastID = entry.id;
    } finally {
      sourceBusy.value = false;
    }
  }

  async function openLibrary(entry, { keepOnboarding = false } = {}) {
    if (sourceBusy.value || disposed) return false;
    const current = ++request;
    ++modeRequest;
    sourceError.value = '';
    loading.value = true;
    zoteroLoading.value = false;
    try {
      if (entry.kind === 'pending') {
        entry = await bookService.ResolveLibraryType(entry.id);
        if (current !== request || disposed) return false;
        libraries.value = libraries.value.map(item => item.id === entry.id ? entry : item);
      }
      let listing = { books: [], directories: [] };
      let nextZotero = null;
      let nextError = '';
      if (entry.kind === 'zotero') {
        // Read ordinary PDFs as well, preserving the folder-mode escape hatch.
        const [files, read] = await Promise.allSettled([
          scan(entry.path),
          bookService.ReadZoteroLibrary(entry.path),
        ]);
        if (files.status === 'fulfilled') listing = files.value;
        if (read.status === 'fulfilled') nextZotero = read.value;
        else nextError = message(read.reason);
        if (files.status === 'rejected' && read.status === 'rejected') throw read.reason;
      } else {
        listing = await scan(entry.path);
      }
      if (current !== request || disposed) return false;
      activeLibrary.value = entry;
      scanDir.value = entry.path;
      books.value = listing.books;
      directories.value = listing.directories;
      hasZotero.value = entry.kind === 'zotero';
      zoteroMode.value = hasZotero.value;
      zoteroLibrary.value = nextZotero;
      zoteroError.value = nextError;
      onboardingZotero.value = '';
      // Failed Zotero reads/setup are not recorded as successful opens.
      if (!nextError && !nextZotero?.localApiSetup) {
        await remember(entry);
        if (!keepOnboarding) showOnboarding.value = false;
      }
      return true;
    } catch (error) {
      if (current === request && !disposed) {
        sourceError.value = '无法打开书库「' + entry.name + '」：' + message(error);
      }
      return false;
    } finally {
      if (current === request) loading.value = false;
    }
  }

  async function setZoteroMode(enabled) {
    if (!activeLibrary.value || loading.value || sourceBusy.value) return;
    const current = ++modeRequest;
    const source = request;
    zoteroMode.value = Boolean(enabled && hasZotero.value);
    zoteroLoading.value = false;
    if (!zoteroMode.value) {
      // Re-scan on fallback: files may have appeared since the Zotero read.
      try {
        const result = await scan(scanDir.value);
        if (source !== request || current !== modeRequest || disposed) return;
        books.value = result.books;
        directories.value = result.directories;
        sourceError.value = '';
        await remember(activeLibrary.value);
        showOnboarding.value = false;
      } catch (error) {
        if (source === request && current === modeRequest) sourceError.value = message(error);
      }
      return;
    }
    zoteroLoading.value = true;
    zoteroError.value = '';
    try {
      const result = await bookService.ReadZoteroLibrary(scanDir.value);
      if (source !== request || current !== modeRequest || disposed) return;
      zoteroLibrary.value = result;
      if (!result.localApiSetup) {
        await remember(activeLibrary.value);
        showOnboarding.value = false;
      }
    } catch (error) {
      if (source === request && current === modeRequest) {
        zoteroLibrary.value = null;
        zoteroError.value = message(error);
      }
    } finally {
      if (source === request && current === modeRequest) zoteroLoading.value = false;
    }
  }

  async function reconcile() {
    const source = request, mode = modeRequest;
    const target = zoteroMode.value ? zoteroLibrary : books;
    const result = zoteroMode.value
      ? await bookService.ReadZoteroLibrary(scanDir.value)
      : await scan(scanDir.value);
    if (disposed || source !== request || mode !== modeRequest) return;
    const next = zoteroMode.value ? result : result.books;
    if (!zoteroMode.value) directories.value = result.directories;
    if (next?.localApiSetup && target.value?.pdfs) {
      if (target.value.server) target.value = { ...target.value, server: '' };
      return;
    }
    if (JSON.stringify(next) !== JSON.stringify(target.value)) target.value = next;
    if (zoteroMode.value) zoteroError.value = '';
  }

  async function addLibrary(kind, path) {
    const entry = await bookService.AddLibrary(kind, path);
    const index = libraries.value.findIndex(item => item.id === entry.id);
    if (index < 0) libraries.value.push(entry);
    else libraries.value[index] = entry;
    return entry;
  }

  const chooseFolder = () => changeSource(async () => {
    const path = await bookService.ChooseDir();
    if (path) return addLibrary('auto', path);
  });

  async function chooseDir() {
    const entry = await chooseFolder();
    if (entry) await openLibrary(entry, { keepOnboarding: showOnboarding.value });
    return entry;
  }

  async function answerZoteroOffer(confirmed) {
    const path = onboardingZotero.value;
    onboardingZotero.value = '';
    if (!confirmed || !path || activeLibrary.value) return;
    const entry = await changeSource(() => addLibrary('zotero', path));
    if (entry) await openLibrary(entry);
  }

  const removeLibrary = id => changeSource(async () => {
    await bookService.RemoveLibrary(id);
    if (activeLibrary.value?.id === id) {
      // The mutation is serialized here, so clear the source without closeLibrary's busy guard.
      sourceBusy.value = false;
      closeLibrary();
      sourceBusy.value = true;
    }
    libraries.value = libraries.value.filter(entry => entry.id !== id);
    if (lastID === id) lastID = '';
  });

  async function loadLibrary(path) {
    if (!path || path === activeLibrary.value?.path) {
      if (activeLibrary.value) return openLibrary(activeLibrary.value);
      return;
    }
    const entry = await changeSource(() => addLibrary('auto', path));
    if (entry) return openLibrary(entry);
  }

  onMounted(async () => {
    try {
      const saved = await bookService.GetLibraryList();
      if (disposed) return;
      libraries.value = saved.entries || [];
      lastID = saved.lastId;
      showOnboarding.value = Boolean(saved.needsOnboarding);
      const previous = libraries.value.find(entry => entry.id === lastID);
      if (previous) {
        showOnboarding.value = false;
        await openLibrary(previous);
      } else if (showOnboarding.value) {
        const path = await bookService.FindZoteroLibrary().catch(() => '') ||
          libraries.value.find(entry => entry.kind === 'zotero')?.path;
        if (!disposed && !activeLibrary.value && !sourceBusy.value) onboardingZotero.value = path || '';
      }
    } catch (error) {
      if (!disposed) sourceError.value = message(error);
    } finally {
      if (!disposed) initialized.value = true;
    }
  });

  onBeforeUnmount(() => { disposed = true; ++request; ++modeRequest; });

  return {
    initialized, showOnboarding, libraries, activeLibrary, onboardingZotero,
    scanDir, books, directories, hasZotero, zoteroMode, zoteroLibrary, zoteroError,
    loading, zoteroLoading, sourceBusy, sourceError,
    reconcile, chooseFolder, chooseDir, openLibrary, closeLibrary, removeLibrary,
    answerZoteroOffer, openOnboardingFolder: chooseDir, loadLibrary,
    setZoteroMode, refreshZotero: () => setZoteroMode(true),
    refreshLibrary: () => loadLibrary(),
  };
}
