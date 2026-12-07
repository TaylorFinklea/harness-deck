package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TaylorFinklea/harness-deck/internal/herdr"
	"github.com/TaylorFinklea/harness-deck/internal/push"
)

// agentSnapshot is the mutex-guarded latest state served by GET /api/agents.
// setAgentSnapshot writes it; handleAgents reads it.
type agentSnapshot struct {
	mu      sync.RWMutex
	agents  []herdr.Agent
	blocked map[string]BlockedAgent
	// answered holds pane keys answered since the last tick. The watcher
	// forgets those entries, so the agent's next block is a new episode (fresh
	// question, fresh push) rather than a reuse of the retained old one.
	answered map[string]bool
}

// markAnswered records that key's current block was answered.
func (s *Server) markAnswered(key string) {
	s.agentsSnap.mu.Lock()
	if s.agentsSnap.answered == nil {
		s.agentsSnap.answered = map[string]bool{}
	}
	s.agentsSnap.answered[key] = true
	s.agentsSnap.mu.Unlock()
}

// takeAnswered returns and clears the answered set.
func (s *Server) takeAnswered() map[string]bool {
	s.agentsSnap.mu.Lock()
	a := s.agentsSnap.answered
	s.agentsSnap.answered = nil
	s.agentsSnap.mu.Unlock()
	return a
}

// herdrClient is the interface the agent watcher uses to interact with herdr.
// *herdr.Client satisfies it; tests inject a fakeHerdr.
type herdrClient interface {
	List(context.Context) ([]herdr.Agent, error)
	Read(context.Context, string, string) (string, bool, error)
	Send(context.Context, string, string) error
}

// BlockedAgent is a herdr agent that is waiting on user input.
type BlockedAgent struct {
	herdr.Agent
	Question string    // captured pane text (trimmed)
	Since    time.Time // first observed blocked (server clock)
}

// herdrCallTimeout bounds every herdr CLI call made by the watcher and the
// answer handler, so a wedged herdr can't stall the tick loop or hold a
// request open indefinitely.
const herdrCallTimeout = 10 * time.Second

// maxAnswerBytes caps an answer typed on the phone. Answers are short replies
// to a prompt; anything larger is a mistake or abuse.
const maxAnswerBytes = 4096

// validAnswer reports why text can't be delivered into a terminal pane, or ""
// if it is fine. `herdr pane run` types the text and presses Enter, so control
// characters (newlines, ESC sequences, Ctrl-C, …) would let one answer submit
// several lines or drive the terminal; a "-"-leading answer would be parsed
// as a flag by herdr's non-POSIX argv parser (it has no "--" terminator).
func validAnswer(text string) string {
	if strings.TrimSpace(text) == "" {
		return "text is required"
	}
	if len(text) > maxAnswerBytes {
		return "answer too long"
	}
	if !utf8.ValidString(text) {
		return "answer must be valid UTF-8"
	}
	for _, r := range text {
		if unicode.IsControl(r) {
			return "answer may not contain control characters or newlines"
		}
	}
	if strings.HasPrefix(text, "-") {
		return "answer may not begin with '-' (herdr would parse it as a flag)"
	}
	return ""
}

// agentState carries the inter-tick state threaded through tickAgents() calls.
// Mirroring watchState for the report watcher, keeping it as a plain struct
// makes tickAgents a pure function of inputs + side-effects, testable without
// goroutines.
type agentState struct {
	blocked map[string]BlockedAgent // pane_id → blocked agent
	misses  map[string]int          // pane_id → consecutive ticks absent from blocked set
	// answered: pane_id → ticks since its answer while still reported
	// blocked (see the answered-block handling in tickAgents).
	answered map[string]int
}

// agentMergeRetained is the agent-channel sibling of mergeRetainedAsks.
// It carries forward any blocked agent from prev that is transiently absent
// from cur (up to askRetainTicks) to prevent a 1-tick status flicker from
// clearing the entry and re-paging on the next reappearance.
//
// excluded is the set of keys that are present in the live herdr agent list
// but intentionally not in cur this tick (blocked+focused: user is already at
// the terminal). Such an exclusion is NOT transient — the agent was suppressed
// on purpose — so those keys are dropped from the retained baseline immediately,
// mirroring how mergeRetainedAsks uses the closed set in sse.go.
func agentMergeRetained(prev, cur map[string]BlockedAgent, misses map[string]int, excluded map[string]bool) (map[string]BlockedAgent, map[string]int) {
	merged := map[string]BlockedAgent{}
	nextMisses := map[string]int{}
	for key, b := range cur {
		merged[key] = b
	}
	for key, b := range prev {
		if excluded[key] {
			continue // intentionally focused — drop immediately, not after retain window
		}
		if _, present := cur[key]; present {
			continue
		}
		if misses[key]+1 >= askRetainTicks {
			continue // expired: drop from the retained set
		}
		nextMisses[key] = misses[key] + 1
		merged[key] = b
	}
	return merged, nextMisses
}

// tickAgents is one agent-watcher iteration: diff the current herdr status
// against prev, fire notifyBlockedAgent for each newly-blocked agent, and
// apply a debounce on clearing to avoid re-paging on transient status flickers.
//
// tickAgents is deliberately free of time.Sleep so tests can drive it directly,
// mirroring the tick/watchState pattern in sse.go.
func (s *Server) tickAgents(parent context.Context, prev agentState) agentState {
	ctx, cancel := context.WithTimeout(parent, herdrCallTimeout)
	defer cancel()
	agents, err := s.agents.List(ctx)
	if err != nil {
		// herdr unreachable or down: keep the previous state, don't clear the
		// inbox on a transient failure. Log once so the operator can investigate.
		log.Printf("harness-deck: herdr list: %v", err)
		return prev
	}

	// Answered blocks. herdr may keep reporting the pane as blocked for a tick
	// or two after the answer lands, so an answered pane is held out of the
	// inbox (no card, no page) until it is seen not blocked, then dropped from
	// the baseline: its old question is stale, and the next block is a new
	// episode that is read and paged afresh. A pane still blocked after
	// askRetainTicks is treated as a new prompt.
	origBlocked := prev.blocked
	pending := map[string]int{}
	for k, n := range prev.answered {
		pending[k] = n
	}
	for k := range s.takeAnswered() {
		pending[k] = 0
	}
	blockedNow := blockedSet(agents)
	// An answer whose delivery was unconfirmed is settled once its pane is
	// seen not blocked, so it is never resent and the next block is free.
	s.answers.settle(blockedNow)
	held := map[string]bool{}  // answered, still reported blocked: hide for now
	stale := map[string]bool{} // answered entries to forget from the baseline
	for k, n := range pending {
		switch {
		case !blockedNow[k]:
			stale[k] = true
			delete(pending, k)
		case n+1 >= askRetainTicks:
			stale[k] = true
			delete(pending, k)
		default:
			held[k] = true
			stale[k] = true
			pending[k] = n + 1
		}
	}
	if len(stale) > 0 {
		pb := make(map[string]BlockedAgent, len(prev.blocked))
		pm := make(map[string]int, len(prev.misses))
		for k, v := range prev.blocked {
			if !stale[k] {
				pb[k] = v
			}
		}
		for k, v := range prev.misses {
			if !stale[k] {
				pm[k] = v
			}
		}
		prev.blocked, prev.misses = pb, pm
	}

	// Build the new blocked set: blocked AND not focused (focused = user is
	// already at the terminal, no notification needed).
	cur := map[string]BlockedAgent{}
	for _, a := range agents {
		if a.Blocked() && !a.Focused && !held[a.Key()] {
			cur[a.Key()] = BlockedAgent{Agent: a}
		}
	}

	// Detect newly-blocked agents (in cur but NOT in prev.blocked). They are
	// paged only after the snapshot is published below, so a browser that
	// fetches on the SSE event always sees the new entries.
	var newlyBlocked []BlockedAgent
	for key, b := range cur {
		if existing, existed := prev.blocked[key]; existed {
			// Still blocked: preserve the captured question and initial timestamp.
			if prev.misses[key] > 0 {
				// Back after a short absence (retained, not paged again): the
				// prompt may have changed, so refresh the captured question.
				if text, _, err := s.agents.Read(ctx, key, "visible"); err == nil && text != "" {
					existing.Question = text
				}
			}
			cur[key] = existing
		} else {
			// Newly blocked: read the pane to capture the question.
			const questionPlaceholder = "(question unavailable — open the agent in herdr)"
			text, truncated, err := s.agents.Read(ctx, key, "visible")
			if err != nil || text == "" {
				b.Question = questionPlaceholder
				if err != nil {
					log.Printf("harness-deck: herdr read %s: %v", key, err)
				} else {
					log.Printf("harness-deck: herdr read %s: empty pane text", key)
				}
			} else {
				// herdr signals truncation when the viewport clipped the question;
				// retry once with the scrollback window to recover the full text.
				if truncated {
					if text2, _, err2 := s.agents.Read(ctx, key, "recent"); err2 == nil && text2 != "" {
						text = text2
					}
				}
				b.Question = text
			}
			b.Since = time.Now()
			cur[key] = b
			newlyBlocked = append(newlyBlocked, b)
		}
	}

	// Compute the intentionally-excluded set: blocked+focused agents that were
	// suppressed from cur this tick. Unlike a transient disappearance (e.g. a
	// 1-tick herdr hiccup), a focused agent should NOT be retained — the user is
	// already at that terminal, so dropping the inbox entry immediately is correct.
	excluded := map[string]bool{}
	for _, a := range agents {
		if a.Blocked() && a.Focused {
			excluded[a.Key()] = true
		}
	}
	for k := range held {
		excluded[k] = true
	}

	// Debounce clearing: carry forward recently-vanished blocked agents up to
	// askRetainTicks ticks so a 1-tick status flicker doesn't drop + re-page.
	// Intentionally-excluded (focused) agents are NOT retained.
	merged, nextMisses := agentMergeRetained(prev.blocked, cur, prev.misses, excluded)
	s.setAgentSnapshot(agents, merged)
	for _, b := range newlyBlocked {
		s.notifyBlockedAgent(b)
	}

	// Tell open views when an entry leaves the inbox (answered, focused, or
	// resumed) so a stale card doesn't sit there until the next new block.
	for key := range origBlocked {
		if _, still := merged[key]; !still {
			if s.hub != nil {
				s.hub.broadcastEvent("agents", "cleared")
			}
			break
		}
	}
	return agentState{blocked: merged, misses: nextMisses, answered: pending}
}

// watchAgents polls herdr on an interval, calling tickAgents each tick to
// detect newly-blocked agents and fire push/SSE. It is the agent-channel
// sibling of watch in sse.go and follows the same tick/state pattern.
// Only called when s.agents != nil (gated by cfg.Agents.Enabled in New).
func (s *Server) watchAgents(interval time.Duration) {
	st := agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}}
	t := time.NewTicker(interval)
	defer t.Stop()
	for range t.C {
		st = s.tickAgents(context.Background(), st)
	}
}

// setAgentSnapshot stores the latest tick output so GET /api/agents can serve
// it without holding the watcher goroutine. Mirrors how usage.Monitor.Samples()
// caches usage snapshots for /api/usage.
func (s *Server) setAgentSnapshot(agents []herdr.Agent, blocked map[string]BlockedAgent) {
	s.agentsSnap.mu.Lock()
	s.agentsSnap.agents = agents
	s.agentsSnap.blocked = blocked
	s.agentsSnap.mu.Unlock()
}

// handleAgents serves the live agent snapshot as JSON:
//
//	{ "blocked": [...BlockedAgent], "agents": [...Agent] }
//
// "blocked" is the subset waiting on user input (not focused); "agents" is the
// full fleet from the last tick. Both are empty arrays (never null) when herdr
// has not reported any agents yet.
func (s *Server) handleAgents(w http.ResponseWriter, _ *http.Request) {
	s.agentsSnap.mu.RLock()
	agents := s.agentsSnap.agents
	blockedMap := s.agentsSnap.blocked
	s.agentsSnap.mu.RUnlock()

	// Convert blocked map to a stable slice for JSON serialisation.
	blocked := make([]BlockedAgent, 0, len(blockedMap))
	for _, b := range blockedMap {
		blocked = append(blocked, b)
	}
	if agents == nil {
		agents = []herdr.Agent{}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"blocked": blocked,
		"agents":  agents,
	})
}

// handleAgentAnswer handles POST /api/agents/{key}/answer.
// Body: { "text": "…", "id": "…", "force": false }. It re-checks the agent's
// live status before delivering so a stale answer never gets sent into an
// active session.
//
// id is a client-minted answer id (see answerLedger). A retry with the same id
// is answered from the record and never typed into the pane a second time.
// Without an id (an older client) only the per-pane unconfirmed guard applies.
// force skips that guard: the user has looked and chosen to send again.
//
// 400 — missing, empty, or malformed text or id.
// 409 — agent not found in herdr's current list, or no longer blocked, or the
//
//	id was already used for another agent.
//
// 503 — agents feature disabled (s.agents is nil), or herdr unreachable.
// 202 — {"status":"unconfirmed"}: herdr reported an error after a send (or an
//
//	earlier answer to this pane is still unconfirmed) and the pane still looks
//	blocked, so the answer may or may not have landed. Nothing was resent.
//
// 200 — {"ok":true,"status":"delivered"}; "duplicate":true when the id was
//
//	already delivered. Broadcasts SSE "agents" / "answered" on a new delivery.
func (s *Server) handleAgentAnswer(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		http.Error(w, "agents feature disabled", http.StatusServiceUnavailable)
		return
	}
	key := r.PathValue("key")

	var body struct {
		Text  string `json:"text"`
		ID    string `json:"id"`
		Force bool   `json:"force"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Reject bad answers up front with a clean 400 (herdr.Send also refuses a
	// flag-like answer, but a 400 is clearer than the 500 it would surface).
	if msg := validAnswer(body.Text); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	if body.ID != "" && !validAnswerID(body.ID) {
		http.Error(w, "answer id must be 1-64 characters of [A-Za-z0-9_-]", http.StatusBadRequest)
		return
	}

	// One answer attempt at a time, so a double tap can't pass the checks
	// twice before either attempt is recorded.
	s.answers.serial.Lock()
	defer s.answers.serial.Unlock()

	if done, ok := s.answerFromRecord(w, key, body.ID); done || !ok {
		return
	}

	// Re-check live status before delivering to avoid sending stale answers.
	ctx, cancel := context.WithTimeout(r.Context(), herdrCallTimeout)
	defer cancel()
	agents, err := s.agents.List(ctx)
	if err != nil {
		http.Error(w, "herdr unavailable: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	s.answers.settle(blockedSet(agents))
	// The pane may have moved on since an unconfirmed attempt with this id.
	if done, ok := s.answerFromRecord(w, key, body.ID); done || !ok {
		return
	}

	var target *herdr.Agent
	for i := range agents {
		if agents[i].Key() == key {
			target = &agents[i]
			break
		}
	}
	if target == nil || !target.Blocked() {
		writeJSONStatus(w, http.StatusConflict, map[string]any{"error": "agent no longer blocked"})
		return
	}

	if !body.Force {
		if _, unsure := s.answers.pending(key); unsure {
			writeJSONStatus(w, http.StatusAccepted, map[string]any{
				"status": "unconfirmed",
				"error":  "an earlier answer to this agent may already have been delivered",
			})
			return
		}
	}

	if err := s.agents.Send(ctx, key, body.Text); err != nil {
		// The text may have been typed before the error. If the pane has
		// already moved on, it was; otherwise say so honestly and never
		// resend on a retry.
		vctx, vcancel := context.WithTimeout(context.Background(), answerVerifyTimeout)
		defer vcancel()
		if after, lerr := s.agents.List(vctx); lerr == nil && !blockedSet(after)[key] {
			s.answerDelivered(w, key, body.ID, false)
			return
		}
		log.Printf("harness-deck: herdr send %s: %v (delivery unconfirmed)", key, err)
		s.answers.record(body.ID, key, answerUnconfirmed, time.Now())
		writeJSONStatus(w, http.StatusAccepted, map[string]any{
			"status": "unconfirmed",
			"error":  "herdr send failed: " + err.Error(),
		})
		return
	}
	s.answerDelivered(w, key, body.ID, false)
}

// answerVerifyTimeout bounds the status check after a failed send. It runs on
// a fresh context because the request's own may be the one that timed out.
const answerVerifyTimeout = 5 * time.Second

// answerFromRecord answers a retry of a known id from the ledger. done reports
// that a response was written; ok=false means the id is unusable (also
// written). Both false-done/true-ok mean "carry on".
func (s *Server) answerFromRecord(w http.ResponseWriter, key, id string) (done, ok bool) {
	if id == "" {
		return false, true
	}
	rec, known := s.answers.lookup(id)
	if !known {
		return false, true
	}
	if rec.key != key {
		writeJSONStatus(w, http.StatusConflict, map[string]any{"error": "answer id was used for another agent"})
		return true, false
	}
	if rec.state == answerDelivered {
		writeJSONStatus(w, http.StatusOK, map[string]any{"ok": true, "status": "delivered", "duplicate": true})
		return true, true
	}
	return false, true
}

// answerDelivered records a delivery and tells open views about it.
func (s *Server) answerDelivered(w http.ResponseWriter, key, id string, duplicate bool) {
	s.answers.record(id, key, answerDelivered, time.Now())
	s.markAnswered(key)
	if s.hub != nil {
		s.hub.broadcastEvent("agents", "answered")
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{"ok": true, "status": "delivered", "duplicate": duplicate})
}

// blockedSet returns the keys of the agents herdr reports as blocked.
func blockedSet(agents []herdr.Agent) map[string]bool {
	m := map[string]bool{}
	for _, a := range agents {
		if a.Blocked() {
			m[a.Key()] = true
		}
	}
	return m
}

func writeJSONStatus(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// notifyBlockedAgent fires on a newly-blocked agent: fires the test seam
// (for Task 5 test compatibility), sends a Web Push to all subscriptions, and
// broadcasts an SSE "agents" event so any open live view updates immediately.
// Mirrors notifyNewAsks in push.go.
func (s *Server) notifyBlockedAgent(b BlockedAgent) {
	// Fire the count seam first so Task 5 tests pass without VAPID keys.
	if s.testAgentNotifyFn != nil {
		s.testAgentNotifyFn()
	}

	p := push.Payload{
		Title: b.Project + " — " + b.Label + " needs you",
		Body:  truncateBody(b.Question),
		Tag:   b.Key(),
		URL:   "/agents",
	}

	if s.testAgentPushFn != nil {
		// Payload seam: lets tests assert on Tag/URL/Body without real VAPID.
		s.testAgentPushFn(p)
	} else if s.pushEnabled() && s.subs != nil && s.subs.Count() > 0 {
		go s.deliverPush(p)
	}

	// Broadcast so any connected browser view refreshes immediately.
	if s.hub != nil {
		s.hub.broadcastEvent("agents", "blocked")
	}
}
