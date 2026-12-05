package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/herdr"
	"github.com/TaylorFinklea/harness-deck/internal/push"
)

type fakeHerdr struct {
	agents     []herdr.Agent
	read       string // returned for source "visible"
	readRecent string // returned for source "recent" (truncated-retry path)
	truncated  bool   // truncated flag returned for the "visible" read
	readErr    error
	listErr    error
	sent       []string // texts passed to Send
}

func (f *fakeHerdr) List(context.Context) ([]herdr.Agent, error) { return f.agents, f.listErr }
func (f *fakeHerdr) Read(_ context.Context, _ string, source string) (string, bool, error) {
	if source == "recent" {
		return f.readRecent, false, f.readErr
	}
	return f.read, f.truncated, f.readErr
}
func (f *fakeHerdr) Send(_ context.Context, _ string, text string) error {
	f.sent = append(f.sent, text)
	return nil
}

func TestTickAgentsFiresOnNewBlock(t *testing.T) {
	fh := &fakeHerdr{read: "apply migration?"}
	s := &Server{agents: fh} // minimal server; see existing tests for the pattern
	var pushes int
	s.testAgentNotifyFn = func() { pushes++ }

	// idle → no block
	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "idle"}}
	st := s.tickAgents(context.Background(), agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}})
	if pushes != 0 || len(st.blocked) != 0 {
		t.Fatalf("idle: pushes=%d blocked=%d, want 0/0", pushes, len(st.blocked))
	}

	// becomes blocked (not focused) → one push, captured question
	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}
	st = s.tickAgents(context.Background(), st)
	if pushes != 1 || len(st.blocked) != 1 {
		t.Fatalf("blocked: pushes=%d blocked=%d, want 1/1", pushes, len(st.blocked))
	}
	if st.blocked["w1:p1"].Question != "apply migration?" {
		t.Errorf("question = %q", st.blocked["w1:p1"].Question)
	}

	// still blocked → no re-fire
	st = s.tickAgents(context.Background(), st)
	if pushes != 1 {
		t.Fatalf("still blocked: pushes=%d, want 1 (no re-fire)", pushes)
	}

	// focused block is suppressed
	fh.agents = []herdr.Agent{{PaneID: "w2:p1", Status: "blocked", Focused: true}}
	st = s.tickAgents(context.Background(), agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}})
	if pushes != 1 || len(st.blocked) != 0 {
		t.Fatalf("focused: pushes=%d blocked=%d, want unchanged/0", pushes, len(st.blocked))
	}
}

func TestNotifyBlockedAgentPayload(t *testing.T) {
	var got push.Payload
	s := &Server{testAgentPushFn: func(p push.Payload) { got = p }}
	s.notifyBlockedAgent(BlockedAgent{Agent: herdr.Agent{Label: "claude", Project: "refrigate", PaneID: "w1:p1"}, Question: "apply?"})
	if got.Tag != "w1:p1" || got.URL != "/agents" {
		t.Errorf("payload = %+v, want tag w1:p1 / url /agents", got)
	}
	if got.Body != "apply?" {
		t.Errorf("body = %q", got.Body)
	}
}

func TestHandleAgentsJSON(t *testing.T) {
	s := &Server{}
	s.setAgentSnapshot([]herdr.Agent{{PaneID: "w1:p1", Status: "blocked", Project: "refrigate"}},
		map[string]BlockedAgent{"w1:p1": {Agent: herdr.Agent{PaneID: "w1:p1", Project: "refrigate"}, Question: "apply?"}})
	rr := httptest.NewRecorder()
	s.handleAgents(rr, httptest.NewRequest("GET", "/api/agents", nil))
	if rr.Code != 200 {
		t.Fatalf("status %d", rr.Code)
	}
	var body struct {
		Blocked []BlockedAgent `json:"blocked"`
	}
	json.NewDecoder(rr.Body).Decode(&body)
	if len(body.Blocked) != 1 || body.Blocked[0].Question != "apply?" {
		t.Errorf("blocked = %+v", body.Blocked)
	}
}

// sendSpyHerdr embeds fakeHerdr and records Send calls via an onSend hook.
type sendSpyHerdr struct {
	fakeHerdr
	onSend func(target, text string)
}

func (f *sendSpyHerdr) Send(_ context.Context, target, text string) error {
	if f.onSend != nil {
		f.onSend(target, text)
	}
	return nil
}

func TestAnswerDisabledWhenAgentsNil(t *testing.T) {
	s := &Server{} // s.agents is nil: feature disabled
	rr := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/agents/w1:p1/answer", strings.NewReader(`{"text":"yes"}`))
	req.SetPathValue("key", "w1:p1")
	s.handleAgentAnswer(rr, req)
	if rr.Code != 503 {
		t.Fatalf("status = %d, want 503 (agents feature disabled)", rr.Code)
	}
}

func TestAnswerRefusesUnblocked(t *testing.T) {
	fh := &fakeHerdr{agents: []herdr.Agent{{PaneID: "w1:p1", Status: "working"}}}
	s := &Server{agents: fh}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/agents/w1:p1/answer", strings.NewReader(`{"text":"yes"}`))
	req.SetPathValue("key", "w1:p1")
	s.handleAgentAnswer(rr, req)
	if rr.Code != 409 {
		t.Fatalf("status = %d, want 409 (no longer blocked)", rr.Code)
	}
}

func TestAnswerDeliversWhenBlocked(t *testing.T) {
	sent := ""
	fh := &sendSpyHerdr{fakeHerdr: fakeHerdr{agents: []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}}, onSend: func(_, t string) { sent = t }}
	s := &Server{agents: fh}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/agents/w1:p1/answer", strings.NewReader(`{"text":"yes"}`))
	req.SetPathValue("key", "w1:p1")
	s.handleAgentAnswer(rr, req)
	if rr.Code != 200 || sent != "yes" {
		t.Fatalf("status=%d sent=%q, want 200/yes", rr.Code, sent)
	}
}

// TestTickAgentsReadError verifies FIX 1: when fakeHerdr.Read returns an error
// the agent is still marked blocked, Question is set to the placeholder, and
// exactly one push fires (not zero, not more).
func TestTickAgentsReadError(t *testing.T) {
	fh := &fakeHerdr{readErr: errors.New("herdr read unavailable")}
	s := &Server{agents: fh}
	var pushes int
	s.testAgentNotifyFn = func() { pushes++ }

	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}
	st := s.tickAgents(context.Background(), agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}})

	if pushes != 1 {
		t.Fatalf("pushes = %d, want 1 (error path still pages)", pushes)
	}
	if len(st.blocked) != 1 {
		t.Fatalf("blocked = %d, want 1 (agent still blocked)", len(st.blocked))
	}
	const wantQ = "(question unavailable — open the agent in herdr)"
	if st.blocked["w1:p1"].Question != wantQ {
		t.Errorf("Question = %q, want placeholder %q", st.blocked["w1:p1"].Question, wantQ)
	}
}

// TestTickAgentsTruncatedRetry verifies the spec's truncated→recent fallback:
// when the "visible" read returns truncated==true, tickAgents retries with the
// "recent" scrollback window and uses that fuller text as the question.
func TestTickAgentsTruncatedRetry(t *testing.T) {
	fh := &fakeHerdr{read: "clipped…", truncated: true, readRecent: "full recovered question"}
	s := &Server{agents: fh}
	s.testAgentNotifyFn = func() {}

	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}
	st := s.tickAgents(context.Background(), agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}})
	if got := st.blocked["w1:p1"].Question; got != "full recovered question" {
		t.Fatalf("Question = %q, want the recent-window text", got)
	}
}

// TestAnswerRejectsFlagLikeText verifies the argv flag-smuggling guard at the
// handler boundary: a "-"-leading answer is refused with 400 before any List or
// Send, so herdr's flag-anywhere parser can't be tricked.
func TestAnswerRejectsFlagLikeText(t *testing.T) {
	fh := &fakeHerdr{agents: []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}}
	s := &Server{agents: fh}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/agents/w1:p1/answer", strings.NewReader(`{"text":"-rf"}`))
	req.SetPathValue("key", "w1:p1")
	s.handleAgentAnswer(rr, req)
	if rr.Code != 400 {
		t.Fatalf("status = %d, want 400 for flag-like answer", rr.Code)
	}
}

// TestTickAgentsFocusedClearsImmediately verifies FIX 2: a blocked+focused agent
// is dropped from the snapshot on the very next tick — it must NOT linger for
// askRetainTicks ticks like a transient disappearance would.
func TestTickAgentsFocusedClearsImmediately(t *testing.T) {
	fh := &fakeHerdr{read: "question?"}
	s := &Server{agents: fh}
	s.testAgentNotifyFn = func() {}

	// Tick 1: blocked+unfocused → enters snapshot.
	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked", Focused: false}}
	st := s.tickAgents(context.Background(), agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}})
	if len(st.blocked) != 1 {
		t.Fatalf("tick 1: blocked = %d, want 1", len(st.blocked))
	}

	// Tick 2: same agent now blocked+focused (intentional exclusion) →
	// must be dropped immediately, not retained for askRetainTicks ticks.
	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked", Focused: true}}
	st = s.tickAgents(context.Background(), st)
	if len(st.blocked) != 0 {
		t.Fatalf("tick 2: blocked = %d, want 0 (focused agent cleared immediately)", len(st.blocked))
	}
}

// TestTickAgentsListError verifies FIX 3a: when fakeHerdr.List returns an error
// tickAgents returns prev unchanged, fires no push, and does not panic.
func TestTickAgentsListError(t *testing.T) {
	fh := &fakeHerdr{listErr: errors.New("herdr down")}
	s := &Server{agents: fh}
	var pushes int
	s.testAgentNotifyFn = func() { pushes++ }

	prev := agentState{
		blocked: map[string]BlockedAgent{
			"w1:p1": {Agent: herdr.Agent{PaneID: "w1:p1"}, Question: "q?"},
		},
		misses: map[string]int{},
	}
	st := s.tickAgents(context.Background(), prev)

	if pushes != 0 {
		t.Fatalf("pushes = %d, want 0 (no new agents on list error)", pushes)
	}
	if len(st.blocked) != 1 {
		t.Fatalf("blocked = %d, want 1 (prev preserved on list error)", len(st.blocked))
	}
	if st.blocked["w1:p1"].Question != "q?" {
		t.Errorf("Question = %q, want q? (question preserved on error)", st.blocked["w1:p1"].Question)
	}
}

// TestTickAgentsClearOnUnblock verifies FIX 3b: a blocked→working transition
// clears the agent from the snapshot after the askRetainTicks debounce window
// (not before, not later).
func TestTickAgentsClearOnUnblock(t *testing.T) {
	fh := &fakeHerdr{read: "question?"}
	s := &Server{agents: fh}
	var pushes int
	s.testAgentNotifyFn = func() { pushes++ }

	// Tick 1: agent blocked → enters snapshot, fires push.
	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}
	st := s.tickAgents(context.Background(), agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}})
	if len(st.blocked) != 1 {
		t.Fatalf("tick 1: blocked = %d, want 1", len(st.blocked))
	}
	if pushes != 1 {
		t.Fatalf("tick 1: pushes = %d, want 1", pushes)
	}

	// Agent transitions to working. Drive askRetainTicks ticks through the
	// debounce window; after that the agent must be gone from the snapshot.
	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "working"}}
	for i := 0; i < askRetainTicks; i++ {
		st = s.tickAgents(context.Background(), st)
		if i < askRetainTicks-1 && len(st.blocked) == 0 {
			t.Fatalf("tick %d (inside debounce window): blocked prematurely cleared", i+2)
		}
	}
	if len(st.blocked) != 0 {
		t.Fatalf("after debounce window: blocked = %d, want 0", len(st.blocked))
	}
	// No additional pushes should fire during unblock.
	if pushes != 1 {
		t.Fatalf("pushes = %d after unblock, want 1 (no re-page)", pushes)
	}
}

// TestAnswerValidation covers the answer checks that keep a phone answer to a
// single typed line: control characters (which `herdr pane run` would type
// into the terminal), blank and oversized answers are refused with 400 and
// never reach Send; an ordinary answer is delivered unchanged.
func TestAnswerValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"plain", `{"text":"yes, go ahead"}`, 200},
		{"leading space then dash", `{"text":" -n"}`, 200},
		{"empty", `{"text":""}`, 400},
		{"blank", `{"text":"   "}`, 400},
		{"newline", `{"text":"yes\nrm -rf ~"}`, 400},
		{"carriage return", `{"text":"yes\r"}`, 400},
		{"escape sequence", `{"text":"\u001b[A"}`, 400},
		{"ctrl-c", `{"text":"\u0003"}`, 400},
		{"too long", `{"text":"` + strings.Repeat("a", maxAnswerBytes+1) + `"}`, 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fh := &fakeHerdr{agents: []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}}
			s := &Server{agents: fh}
			rr := httptest.NewRecorder()
			req := httptest.NewRequest("POST", "/api/agents/w1:p1/answer", strings.NewReader(tc.body))
			req.SetPathValue("key", "w1:p1")
			s.handleAgentAnswer(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %s)", rr.Code, tc.want, rr.Body.String())
			}
			if tc.want != 200 && len(fh.sent) != 0 {
				t.Fatalf("Send called with %q for a rejected answer", fh.sent)
			}
			if tc.want == 200 && len(fh.sent) != 1 {
				t.Fatalf("Send calls = %d, want 1", len(fh.sent))
			}
		})
	}
}

// TestTickAgentsBroadcastsWhenCleared verifies that an entry leaving the inbox
// (here: the agent resumed, past the retain window) emits an "agents" SSE event,
// so an open needs-you view drops the stale card without waiting for a new block.
func TestTickAgentsBroadcastsWhenCleared(t *testing.T) {
	fh := &fakeHerdr{read: "question?"}
	s := &Server{agents: fh, hub: newHub()}
	s.testAgentNotifyFn = func() {}
	ch := s.hub.add()

	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}
	st := s.tickAgents(context.Background(), agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}})
	<-ch // the "blocked" event from the new block

	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "working"}}
	for i := 0; i < askRetainTicks; i++ {
		st = s.tickAgents(context.Background(), st)
	}
	if len(st.blocked) != 0 {
		t.Fatalf("blocked = %d after the retain window, want 0", len(st.blocked))
	}
	select {
	case m := <-ch:
		if m.event != "agents" || m.data != "cleared" {
			t.Fatalf("got %s/%s, want agents/cleared", m.event, m.data)
		}
	default:
		t.Fatal("no SSE event when the blocked agent cleared")
	}
}

// fakeHerdr's Read returns f.read; these tests change it between ticks to
// model the agent reaching a new prompt.

// TestTickAgentsAnsweredThenNewPrompt: after an answer, the next block on the
// same pane is a new episode — its question is re-read and it is paged again,
// even if it arrives inside the retain window.
func TestTickAgentsAnsweredThenNewPrompt(t *testing.T) {
	fh := &fakeHerdr{read: "first question?"}
	s := &Server{agents: fh}
	pages := 0
	s.testAgentNotifyFn = func() { pages++ }
	st := agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}}

	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}
	st = s.tickAgents(context.Background(), st)
	s.markAnswered("w1:p1")

	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "working"}}
	st = s.tickAgents(context.Background(), st)
	if len(st.blocked) != 0 {
		t.Fatalf("answered agent still in inbox: %+v", st.blocked)
	}

	fh.read = "second question?"
	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}
	st = s.tickAgents(context.Background(), st)
	if got := st.blocked["w1:p1"].Question; got != "second question?" {
		t.Fatalf("Question = %q, want the new prompt", got)
	}
	if pages != 2 {
		t.Fatalf("pages = %d, want 2 (one per block episode)", pages)
	}
}

// TestTickAgentsAnsweredStatusLag: herdr may still report the pane blocked
// right after the answer lands. That must not re-page or show the old card.
func TestTickAgentsAnsweredStatusLag(t *testing.T) {
	fh := &fakeHerdr{read: "question?"}
	s := &Server{agents: fh}
	pages := 0
	s.testAgentNotifyFn = func() { pages++ }
	st := agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}}

	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}}
	st = s.tickAgents(context.Background(), st)
	s.markAnswered("w1:p1")

	st = s.tickAgents(context.Background(), st) // still "blocked" (lag)
	if pages != 1 {
		t.Fatalf("pages = %d, want 1 (no re-page during status lag)", pages)
	}
	if len(st.blocked) != 0 {
		t.Fatalf("answered card still shown during lag: %+v", st.blocked)
	}

	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "working"}}
	st = s.tickAgents(context.Background(), st)
	if len(st.answered) != 0 || len(st.blocked) != 0 {
		t.Fatalf("state not settled: answered=%v blocked=%v", st.answered, st.blocked)
	}
}

// TestTickAgentsPublishesBeforeNotify: the snapshot a browser fetches on the
// SSE event must already contain the newly-blocked agent.
func TestTickAgentsPublishesBeforeNotify(t *testing.T) {
	fh := &fakeHerdr{read: "q?"}
	s := &Server{agents: fh}
	seen := false
	s.testAgentNotifyFn = func() {
		s.agentsSnap.mu.RLock()
		_, seen = s.agentsSnap.blocked["w1:p2"]
		s.agentsSnap.mu.RUnlock()
	}
	fh.agents = []herdr.Agent{{PaneID: "w1:p1", Status: "blocked"}, {PaneID: "w1:p2", Status: "blocked"}}
	s.tickAgents(context.Background(), agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}})
	if !seen {
		t.Fatal("notify fired before the snapshot held every newly-blocked agent")
	}
}
