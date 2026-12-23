package app

import "sync"

// A change of what the status says of a source is news: every Host publishes
// the status when it happens, instead of when the next tick comes. The news is
// noted under sourcesMu and published by one goroutine of the Host's, which
// runs only while there is news, so a source's goroutine never waits for a
// stream and an idle Host holds no goroutine.
//
// Every NewHost must be paired with a Close, which takes the Host off hosts;
// the registry is process-wide and nothing else removes one.
var (
	hostsMu sync.Mutex
	hosts   = map[*Host]struct{}{}
)

// sourceNews is a Host's news of its sources: pending says there is some that
// is not published, and publishing that a worker is on it.
type sourceNews struct {
	mu         sync.Mutex
	pending    bool
	publishing bool
}

// notifySourceChange tells every Host that a source's word changed.
func notifySourceChange() {
	hostsMu.Lock()
	defer hostsMu.Unlock()
	for h := range hosts {
		h.news.note(h)
	}
}

// note records news and starts the worker unless one is running. The worker
// reads the status after it takes the news, so the last status holds the last
// change, and several changes close together may become one status.
func (n *sourceNews) note(h *Host) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.pending = true
	if n.publishing || h.lifeCtx.Err() != nil {
		return
	}
	n.publishing = true
	go func() {
		for {
			n.mu.Lock()
			if !n.pending {
				n.publishing = false
				n.mu.Unlock()
				return
			}
			n.pending = false
			n.mu.Unlock()
			h.publishStatus()
		}
	}()
}

// watchSources puts the Host on the list of those that get the news; Close
// takes it off.
func (h *Host) watchSources() {
	hostsMu.Lock()
	hosts[h] = struct{}{}
	hostsMu.Unlock()
}

func (h *Host) unwatchSources() {
	hostsMu.Lock()
	delete(hosts, h)
	hostsMu.Unlock()
}
