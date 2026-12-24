// One way to read something that a write can change: the pages that read the config (Settings, Pipeline, Replay) use it so
// that a late answer is never the page's last word.

/**
 * Reads until nothing newer was told while the answer was on its way. told() counts what the page was told from elsewhere
 * (a draft that came as an event, or as the answer of a write): the answer may be older than that, and would put the
 * older one back. What the page reads along with it goes inside read: a second wait after this one would open the gap again.
 */
export async function readPast(read, told) {
  for (;;) {
    const before = told();
    const answer = await read();
    if (told() === before) return answer;
  }
}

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

/**
 * What a page that writes the draft hears of drafts from elsewhere. It takes none from an event: the event can be older
 * than the answer the page has, and its draft can be one of another running config, whose steps have the numbers of the
 * old one. The page reads both again, and not while it is writing: that brings a draft of its own.
 * have(): the draft the page has, or null; busy(everything): the page is writing; load(): it reads the config again.
 */
export function createNews({ have, busy, load }) {
  let told; // the rev of the last draft the page was told of ("" for none), or null to read everything again; undefined when nothing is owed
  const revOf = (draft) => (draft ? draft.rev : "");
  /** Reads now if something is owed. The page calls it when it is done writing. */
  function look() {
    if (told === undefined || busy(told === null)) return;
    const rev = told;
    told = undefined;
    if (rev === null || rev !== revOf(have())) load();
  }
  return {
    draft(draft) {
      if (told !== null) told = revOf(draft);
      look();
    },
    everything() {
      told = null;
      look();
    },
    look,
  };
}
