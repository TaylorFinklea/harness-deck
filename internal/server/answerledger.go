package server

import (
	"sync"
	"time"
)

// answerLedger makes phone answers idempotent. `herdr pane run` types the
// answer and only then reports success, so an error or timeout (or a dropped
// HTTP response) leaves the phone unsure whether the text landed. Without a
// record, a retry would type the same answer into the terminal a second time.
//
// Each answer carries a client-minted id. The ledger remembers what happened
// to each id and which pane has an answer whose delivery is unconfirmed, so a
// retry is answered from the record instead of sending again.
//
// The zero value is ready to use.
type answerLedger struct {
	mu sync.Mutex
	// serial orders whole answer attempts (check → send → record), so two
	// taps of the same answer can't both pass the check before either records.
	serial sync.Mutex
	ids    map[string]answerRecord // answer id → outcome
	// unconfirmed: pane key → id of the answer whose delivery is unknown.
	unconfirmed map[string]string
}

type answerState int

const (
	answerDelivered   answerState = iota + 1 // send succeeded, or the pane moved on after it
	answerUnconfirmed                        // send errored; the text may have been typed
)

type answerRecord struct {
	key   string
	state answerState
	at    time.Time
}

// answerLedgerTTL bounds how long an id is remembered. A retry comes seconds
// after the original; anything older is a new episode.
const answerLedgerTTL = 15 * time.Minute

func (l *answerLedger) lookup(id string) (answerRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.ids[id]
	return r, ok
}

// pending returns the id of key's unconfirmed answer, if any.
func (l *answerLedger) pending(key string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	id, ok := l.unconfirmed[key]
	return id, ok
}

func (l *answerLedger) record(id, key string, st answerState, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expireLocked(now)
	if l.ids == nil {
		l.ids = map[string]answerRecord{}
	}
	if l.unconfirmed == nil {
		l.unconfirmed = map[string]string{}
	}
	if id != "" {
		l.ids[id] = answerRecord{key: key, state: st, at: now}
	}
	switch st {
	case answerUnconfirmed:
		l.unconfirmed[key] = id
	case answerDelivered:
		l.resolveLocked(key)
	}
}

// settle resolves every unconfirmed answer whose pane is no longer blocked:
// the agent moved on, so the answer is treated as delivered and is never sent
// again. The agent watcher calls it each tick; the answer handler calls it
// for one pane before deciding anything.
func (l *answerLedger) settle(blockedNow map[string]bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key := range l.unconfirmed {
		if !blockedNow[key] {
			l.resolveLocked(key)
		}
	}
}

func (l *answerLedger) resolveLocked(key string) {
	id, ok := l.unconfirmed[key]
	if !ok {
		return
	}
	delete(l.unconfirmed, key)
	if r, ok := l.ids[id]; ok {
		r.state = answerDelivered
		l.ids[id] = r
	}
}

func (l *answerLedger) expireLocked(now time.Time) {
	for id, r := range l.ids {
		if now.Sub(r.at) > answerLedgerTTL {
			delete(l.ids, id)
			if l.unconfirmed[r.key] == id {
				delete(l.unconfirmed, r.key)
			}
		}
	}
}

// validAnswerID reports whether id is an acceptable client-minted answer id:
// 1–64 characters of [A-Za-z0-9_-]. Empty means "no id" (an older client).
func validAnswerID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}
