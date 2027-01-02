package server

import (
	"context"
	"encoding/json"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/notify"
	"github.com/TaylorFinklea/harness-deck/internal/push"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
	"github.com/TaylorFinklea/harness-deck/internal/store"
)

// maxPushBody caps a notification body before encryption. Web Push limits the
// aes128gcm record (the encrypt path advertises a 4096-byte record), and the
// push service silently drops an oversized payload. 2000 bytes leaves ample
// room for the title, tag, URL, and JSON overhead while still delivering a
// usable preview of a large ask prompt.
const maxPushBody = 2000

// truncateBody returns body unchanged when it fits within maxPushBody bytes,
// otherwise a rune-boundary-safe prefix with a trailing ellipsis.
func truncateBody(body string) string {
	if len(body) <= maxPushBody {
		return body
	}
	const ellipsis = "…"
	cut := maxPushBody - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(body[cut]) {
		cut--
	}
	return body[:cut] + ellipsis
}

// pushEnabled reports whether VAPID keys are loaded. Endpoints return 503
// when disabled so the settings UI can suggest running `harness-deck vapid`.
func (s *Server) pushEnabled() bool { return s.pushKeys != nil }

// handleVAPIDKey returns the application-server public key so the browser
// can pass it to PushManager.subscribe().
func (s *Server) handleVAPIDKey(w http.ResponseWriter, _ *http.Request) {
	if !s.pushEnabled() {
		http.Error(w, "push not configured — run `harness-deck vapid`", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"key": s.pushKeys.PublicB64URL(),
	})
}

// handlePushSubscribe stores a browser-side PushSubscription. The body is
// whatever subscription.toJSON() produced; we store it verbatim.
func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	if !s.pushEnabled() {
		http.Error(w, "push not configured", http.StatusServiceUnavailable)
		return
	}
	var sub push.Subscription
	if err := json.NewDecoder(r.Body).Decode(&sub); err != nil {
		http.Error(w, "bad request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if sub.Endpoint == "" || sub.Keys.P256dh == "" || sub.Keys.Auth == "" {
		http.Error(w, "subscription missing endpoint or keys", http.StatusBadRequest)
		return
	}
	if err := s.subs.Add(sub); err != nil {
		http.Error(w, "store subscription: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// pushUnsubscribeRequest is the POST body for removing a subscription.
type pushUnsubscribeRequest struct {
	Endpoint string `json:"endpoint"`
}

// handlePushUnsubscribe drops the subscription identified by its endpoint.
// Idempotent.
func (s *Server) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	var req pushUnsubscribeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Endpoint == "" {
		http.Error(w, "missing endpoint", http.StatusBadRequest)
		return
	}
	if err := s.subs.Remove(req.Endpoint); err != nil {
		http.Error(w, "remove: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// handlePushStatus reports whether push is wired up and how many
// subscriptions are stored — used by the settings view header.
func (s *Server) handlePushStatus(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	resp := map[string]any{
		"enabled":            s.pushEnabled(),
		"subscription_count": s.subs.Count(),
	}
	if s.pushEnabled() {
		resp["public_key"] = s.pushKeys.PublicB64URL()
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// askDigest is the fingerprint of one report's open interactive blocks, by
// block_id. The watcher diffs digests between polls and
// sends a push for every block id that appears in the new digest but not
// the previous one. Keying on id rather than count means answering one
// ask never re-fires a push, and an answered ask being replaced by a
// fresh ask still does.
type askDigest map[string]openAsk

// openAsk is one open question. Asked is manifest.Asked. Again is the time of its answer, if
// it has one that does not count for these words. A newer answer is news.
type openAsk struct {
	prompt, asked, again string
}

// unread stands in for that time while the answers cannot be read.
const unread = "?"

// toldAsks is every wording of a question that was announced in this run of Deck, by channel.
type toldAsks map[string]bool

// tell notes that a question is announced. It says no if the question is only asked again with
// words that were announced before, and nobody answered since. So an agent that goes back and
// forth between two wordings does not keep notifying.
func (t toldAsks) tell(channel, report, id string, ask openAsk) bool {
	tag := strings.Join([]string{channel, report, id, ask.asked, ask.again}, "\x00")
	before := t[tag]
	t[tag] = true
	return !before || ask.again == ""
}

// currentAskDigests builds a digest for every indexed entry that has
// open asks, plus a quick lookup table from key → entry. A read failure
// for one report is logged and silently dropped — the next poll will
// retry, and the missed push is worth less than the risk of a watcher
// crash.
func (s *Server) currentAskDigests(previous map[nativeTarget]bool) (map[string]askDigest, map[string]store.Entry, map[nativeTarget]bool) {
	targets := map[nativeTarget]bool{}
	observed := map[string]bool{}
	digests := map[string]askDigest{}
	entries := map[string]store.Entry{}
	for _, e := range s.store.Entries() {
		// What cannot be read says nothing of what is open, also in a finished report. A draft
		// asks nothing yet.
		if (e.OpenAsks == 0 && (!e.AnswersUnreadable || e.Status == "draft")) || e.Archived {
			observed[e.Dir] = true
			continue
		}
		key := reportKey(e.Project, e.Run)
		rep, loaded, err := s.store.Get(e.Project, e.Run)
		if err != nil || rep == nil {
			log.Printf("harness-deck: ask digest skip %s: %v", key, err)
			continue
		}
		answers, answerErr := respond.LoadFor(e.Dir, e.Project, e.Run)
		if e.AnswersUnreadable = answerErr != nil; e.AnswersUnreadable {
			answers = respond.File{} // a part of it says nothing
		}
		if s.native != nil && loaded.Dir == e.Dir {
			observed[e.Dir] = true
			// Never treat a failed read as an answer or a new question.
			// At startup seed the entire possible backlog. After startup
			// retain only known targets still eligible in the report.
			for _, t := range reportTargets(e, rep, answers) {
				if answerErr == nil {
					targets[t] = true
					continue
				}
				if previous == nil {
					b, _ := manifest.Question(rep, t.Block)
					t.again = unread + " " + manifest.Asked(b)
					targets[t] = true
					continue
				}
				for known := range previous { // as it was, also if it is asked again
					same := known
					if same.again = ""; same == t {
						targets[known] = true
					}
				}
			}
			// Lenient parsing can leave a broken decision body empty. Its
			// ID may preserve a baseline but cannot trigger a new send.
			if rep.Status == "awaiting-review" && !rep.Archived {
				for _, b := range rep.Blocks {
					if b.Body != nil || (b.Type != "approval" && b.Type != "decision") {
						continue
					}
					var raw struct{ ID string }
					if json.Unmarshal(b.Raw, &raw) != nil || raw.ID == "" {
						continue
					}
					t := nativeTarget{Kind: "report", Project: e.Project, ID: e.Run, Block: raw.ID, source: e.Dir}
					if _, answered := answers.Responses[raw.ID]; !answered && (previous == nil || previous[t]) {
						targets[t] = true
					}
				}
			}
		}
		if e.OpenAsks == 0 && answerErr == nil {
			continue
		}
		entries[key] = e
		d := askDigest{}
		for _, b := range rep.Blocks {
			if !manifest.InteractiveTypes[b.Type] {
				continue
			}
			id := manifest.InteractiveID(b)
			if id == "" {
				continue
			}
			if answers.Open(rep, b) {
				d[id] = openAsk{manifest.BlockPrompt(b), manifest.Asked(b), answers.Responses[id].At}
				if answerErr != nil {
					d[id] = openAsk{manifest.BlockPrompt(b), manifest.Asked(b), unread}
				}
			}
		}
		if len(d) > 0 {
			digests[key] = d
		}
	}
	// A corrupt manifest can drop out of the index for many scans. Keep
	// its native baseline until we can read it or it is actually removed.
	for t := range previous {
		if !observed[t.source] {
			if _, err := os.Stat(filepath.Join(t.source, "report.json")); !os.IsNotExist(err) {
				targets[t] = true
			}
		}
	}
	return digests, entries, targets
}

// notifyNewAsks sends one push per ask that appeared in cur but not prev
// AND fans the same notification out to every configured destination
// (Slack / Discord / webhook). First-tick prev is empty, so an existing
// inbox of asks does not spam either channel at startup — only delta
// from the first observed snapshot.
//
// A question that is open again, because its report was worded anew after the
// answer, is announced once for each wording. That also holds if the answer and
// the new wording came between two polls.
func (s *Server) notifyNewAsks(prev, cur map[string]askDigest, entries map[string]store.Entry, told toldAsks) {
	havePush := s.pushEnabled() && s.subs.Count() > 0
	s.notifMu.RLock()
	haveFanout := len(s.cfg.Notifications) > 0
	s.notifMu.RUnlock()
	haveTestSeam := s.testNotifyFn != nil
	if !havePush && !haveFanout && !haveTestSeam {
		return
	}
	for key, curAsks := range cur {
		prevAsks := prev[key]
		if entries[key].AnswersUnreadable { // they can all be answered, so a new one is for later
			maps.DeleteFunc(curAsks, func(id string, _ openAsk) bool { _, known := prevAsks[id]; return !known })
			for id := range curAsks {
				curAsks[id] = prevAsks[id]
			}
			continue
		}
		for id, ask := range curAsks {
			before, existed := prevAsks[id]
			if existed && (ask.again == "" || before == ask) {
				continue
			}
			// Deck started while the answers could not be read, and it was open then.
			was := existed && before.again == unread && before.asked == ask.asked
			if !told.tell("web", key, id, ask) || was {
				continue
			}
			// Fire the test seam, if any, once per new ask (before any real
			// push/fanout so tests can count without needing real VAPID keys).
			if s.testNotifyFn != nil {
				s.testNotifyFn()
			}
			entry := entries[key]
			title := entry.Title
			if title == "" {
				title = entry.Run
			}
			// Cap the body before it reaches the encrypted push payload:
			// Web Push limits the aes128gcm record, so an oversized body is
			// silently dropped by the push service. A preview still delivers.
			body := truncateBody(ask.prompt)
			reportPath := "/r/" + key + "?block=" + url.QueryEscape(id)
			if havePush {
				go s.deliverPush(push.Payload{
					Title:   entry.Project + " — " + title,
					Body:    body,
					Tag:     key + ":" + id,
					URL:     reportPath, // service worker resolves against origin
					Project: entry.Project,
					Run:     entry.Run,
				})
			}
			if haveFanout {
				// Snapshot under the read lock so a CRUD edit happening
				// mid-tick doesn't slice into a half-written slice.
				s.notifMu.RLock()
				dests := append([]notify.Destination(nil), s.cfg.Notifications...)
				s.notifMu.RUnlock()
				notify.Fanout(context.Background(), notify.Notification{
					Title:   entry.Project + " — " + title,
					Body:    body,
					Tag:     key + ":" + id,
					URL:     s.cfg.BaseURL() + reportPath,
					Project: entry.Project,
					Run:     entry.Run,
				}, dests, log.Printf)
			}
		}
	}
}

// Use the same segment boundaries in watcher keys and navigation links, even
// if a manifest project or run contains a slash or a literal percent escape.
func reportKey(project, run string) string {
	return url.PathEscape(project) + "/" + url.PathEscape(run)
}

// publicReportURL builds an absolute, externally-reachable URL for a
// report — what Slack / Discord need so a click in chat lands on the
// dashboard page. It defers to cfg.BaseURL() for the canonical origin
// (PublicURL when set, otherwise scheme://host:port with a loopback
// substitution for an unspecified bind), then appends the report path.
func (s *Server) publicReportURL(project, run string) string {
	return s.cfg.BaseURL() + "/r/" + reportKey(project, run)
}

// Encoded IDs and JSON escapes can exhaust the budget even for a short
// preview. Reserve 86 bytes for the aes128gcm header, 16 for the tag and
// one for the delimiter. Never truncate a link into a different item.
func fitPush(p push.Payload) push.Payload {
	fits := func() bool {
		data, _ := json.Marshal(p)
		return len(data) <= 4096-86-16-1
	}
	if fits() {
		return p
	}
	p.Body = ""
	if fits() {
		return p
	}
	p = push.Payload{Title: "harness-deck", URL: p.URL}
	if !fits() {
		p.URL = "/"
	}
	return p
}

// deliverPush sends one payload to every stored subscription, dropping
// any the push service reports as Gone (404/410) so stale entries don't
// accumulate forever.
func (s *Server) deliverPush(payload push.Payload) {
	subs := s.subs.All()
	if len(subs) == 0 || s.pushKeys == nil {
		return
	}
	payload = fitPush(payload)
	sender := push.NewSender(s.pushKeys, s.pushSubject())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, sub := range subs {
		status, err := sender.Send(ctx, sub, payload)
		switch {
		case err != nil:
			log.Printf("harness-deck: push send error: %v", err)
		case status == 404 || status == 410:
			log.Printf("harness-deck: dropping gone subscription %s", sub.Endpoint)
			// Match on endpoint+keys so a fresh re-subscription that reused
			// the same endpoint URL with new keys is not pruned by mistake.
			_ = s.subs.RemoveIfMatches(sub.Endpoint, sub.Keys)
		case status >= 400:
			log.Printf("harness-deck: push rejected %d for %s", status, sub.Endpoint)
		}
	}
}

// defaultPushSubject is the contact embedded in the VAPID JWT's "sub"
// claim per RFC 8292. Apple's Push Service is the strictest validator
// of this field — it rejects with HTTP 403 when the sub is a mailto:
// without a real public TLD ("mailto:harness-deck@localhost" fails,
// for example). The repo URL form is universally accepted: Apple
// only checks URL syntax, not reachability, so no live endpoint is
// needed and we still leak no operator PII.
const defaultPushSubject = "https://github.com/TaylorFinklea/harness-deck"

// pushSubject resolves the VAPID contact: the config's push_subject when set
// (forks and self-hosters supply their own), else defaultPushSubject.
func (s *Server) pushSubject() string {
	if s.cfg.PushSubject != "" {
		return s.cfg.PushSubject
	}
	return defaultPushSubject
}
