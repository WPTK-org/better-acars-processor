// One way to read something that a write can change: the pages that read the config (Settings, Pipeline, Replay) use it so
// that a late answer is never the page's last word.

/**
 * One read at a time. A read asked for while one is out is not the last word of the one on its way (it may have been
 * asked before whatever calls for this one), so one more follows it; every caller that asked meanwhile gets the
 * answer of that follow-up, not of the read that was out.
 */
export function serialReads(read) {
  let loading = null;
  let queued = null;
  function load() {
    if (!loading) {
      loading = read().finally(() => {
        loading = null;
      });
      return loading;
    }
    if (!queued) {
      queued = loading
        .catch(() => {})
        .then(() => {
          queued = null;
          return load();
        });
    }
    return queued;
  }
  load.busy = () => !!loading || !!queued;
  return load;
}
