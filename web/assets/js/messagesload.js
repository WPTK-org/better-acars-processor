// How the Messages page keeps its list true: one load at a time, records from the event stream that arrive during a
// load wait until it is done, an answer that comes after a newer load was started is dropped, and the total counts a
// record once. No document in here, so node tests drive it; messages.js draws what it reports.

import { upsert } from "./model.js";

/**
 * o: { fetchView(): the view for an answer, afterLoad(view): called with it before it is shown, toRow(rec): a row,
 *      start(): called when a load starts and returns what to call when it ends, onLoaded(), onUpdate(rec) and
 *      onFailed(err, kept) } where kept says a list was already shown. Returns { view, loaded, load, push }.
 */
export function createLoader(o) {
  let gen = 0; // the newest load; an older answer that arrives after it is dropped
  let loading = false;
  let queue = []; // records that arrived while a load was in flight, applied once it is done
  let topN = 0; // the highest record number seen, so only a newer record adds to the total
  const self = {
    view: { kept: 0, keptAttention: 0, attentionCap: 100, total: 0, since: null, rows: [] },
    loaded: false,
    async load() {
      const mine = ++gen;
      loading = true;
      const before = queue.length; // what waits already is in this answer, or in none
      const done = o.start ? o.start() : null;
      try {
        const view = await o.fetchView();
        if (mine !== gen) return;
        self.view = view;
        topN = self.view.rows.reduce((a, r) => Math.max(a, r.n), 0);
        if (o.afterLoad) await o.afterLoad(self.view);
        if (mine !== gen) return;
        queue = queue.slice(before);
      } catch (err) {
        if (mine !== gen) return;
        loading = false;
        if (err && err.status === 401) return;
        if (self.loaded) drain(true);
        o.onFailed(err, self.loaded);
        return;
      } finally {
        if (done) done();
      }
      loading = false;
      self.loaded = true;
      drain(false);
      o.onLoaded();
    },
    /** One record from the stream: it waits during a load, is applied after the first one, and is dropped before it. */
    push(rec) {
      if (loading) queue.push(rec);
      else if (self.loaded) apply(rec, true);
    },
  };

  function apply(rec, redraw) {
    const row = o.toRow(rec);
    const had = self.view.rows.some((r) => r.id === rec.id);
    self.view.rows = upsert(self.view.rows, row);
    if (!had && row.n > topN) self.view.total += 1;
    topN = Math.max(topN, row.n);
    if (redraw) o.onUpdate(rec);
  }

  function drain(redraw) {
    const q = queue;
    queue = [];
    for (const rec of q) apply(rec, redraw);
  }

  return self;
}
