// A gap means one or more desktop notices were missed. Reconcile the current
// view against local storage before advancing the version.
export function createSyncRefresh({ readVersion, refresh, retryDeferred, onError }) {
  let queue = Promise.resolve();
  let applied = 0;
  let checking = false;

  function enqueue(work) {
    queue = queue.then(work).catch(onError);
    return queue;
  }

  return {
    committed({ DisplayVersion: version, Records: records }) {
      return enqueue(async () => {
        if (version <= applied) return;
        await refresh(version === applied + 1 ? records : null);
        applied = version;
      });
    },
    resume() {
      if (checking) return queue;
      checking = true;
      return enqueue(async () => {
        try {
          const version = await readVersion();
          if (version > applied) {
            await refresh(null);
            applied = version;
          }
          await retryDeferred?.();
        } finally {
          checking = false;
        }
      });
    },
  };
}
