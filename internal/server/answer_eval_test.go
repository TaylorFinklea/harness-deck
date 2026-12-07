package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/herdr"
)

// Answer-delivery eval: phone answers that hit a lost response.
//
// `herdr pane run` types an answer into an agent's terminal and only then
// reports back. If it errors or times out after typing, or the phone never
// sees the reply, the phone can't tell whether the answer landed and the user
// taps Send again. Each scenario scripts that situation against a simulated
// pane and grades the final state, not the messages:
//
//   - typed:    what actually reached the terminal (the ground truth)
//   - statuses: what the phone was told at each step
//
// Passing means: an answer is typed at most once per id; "delivered" (200) is
// only claimed when the send succeeded or the pane visibly moved on; when that
// can't be checked the phone hears "unconfirmed" (202), never a false success;
// and only an explicit force from the user ever types a second time.
//
// Run: go test ./internal/server -run TestAnswerDeliveryEval -v

// simPane is a scripted herdr with one pane. Unlike fakeHerdr it models what
// the terminal received, so the grader can check the end state directly.
type simPane struct {
	mu      sync.Mutex
	key     string
	blocked bool
	typed   []string // every answer that reached the terminal

	sendErr      bool // Send types the text, then reports an error
	sendRefuses  bool // Send reports an error without typing anything
	lag          int  // after an answer lands, List keeps reporting blocked this many times
	lagLeft      int
	listFailFrom int // List fails from this call number on (0 = never)
	listCalls    int
}

func (p *simPane) List(context.Context) ([]herdr.Agent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listCalls++
	if p.listFailFrom > 0 && p.listCalls >= p.listFailFrom {
		return nil, errors.New("herdr: socket unavailable")
	}
	status := "working"
	if p.blocked {
		status = "blocked"
	} else if p.lagLeft > 0 {
		p.lagLeft--
		status = "blocked"
	}
	return []herdr.Agent{{PaneID: p.key, Status: status}}, nil
}

func (p *simPane) Read(context.Context, string, string) (string, bool, error) {
	return "apply migration? [y/n]", false, nil
}

func (p *simPane) Send(_ context.Context, _ string, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sendRefuses {
		return errors.New("herdr: pane busy")
	}
	p.typed = append(p.typed, text)
	p.blocked = false
	p.lagLeft = p.lag
	if p.sendErr {
		return errors.New("signal: killed") // the 10s timeout firing after typing
	}
	return nil
}

func (p *simPane) set(f func(*simPane)) {
	p.mu.Lock()
	f(p)
	p.mu.Unlock()
}

// step is one thing that happens in a scenario.
type step struct {
	post  string         // answer JSON body to POST (empty: skip)
	tick  bool           // run one agent-watcher tick
	setup func(*simPane) // change the simulated world
	want  int            // expected HTTP status for post
}

func postAnswer(s *Server, key, body string) (int, map[string]any) {
	rr := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/agents/"+key+"/answer", strings.NewReader(body))
	req.SetPathValue("key", key)
	s.handleAgentAnswer(rr, req)
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr.Code, out
}

func TestAnswerDeliveryEval(t *testing.T) {
	const key = "w1:p1"
	yes := func(id string) string { return fmt.Sprintf(`{"text":"yes","id":%q}`, id) }

	cases := []struct {
		name      string
		pane      *simPane
		steps     []step
		wantTyped int
	}{
		{
			// Reference: delivered, the phone lost the reply and retried.
			name: "reference: lost response, retry with same id",
			pane: &simPane{blocked: true, lag: 1},
			steps: []step{
				{post: yes("a1"), want: 200},
				{post: yes("a1"), want: 200}, // answered from the record
			},
			wantTyped: 1,
		},
		{
			name: "send errors after typing, pane already moved on",
			pane: &simPane{blocked: true, sendErr: true},
			steps: []step{
				{post: yes("a1"), want: 200}, // verified by the pane leaving blocked
				{post: yes("a1"), want: 200},
			},
			wantTyped: 1,
		},
		{
			name: "send errors after typing, pane lags: unconfirmed, then settled",
			pane: &simPane{blocked: true, sendErr: true, lag: 2},
			steps: []step{
				{post: yes("a1"), want: 202}, // can't tell yet: say so
				{post: yes("a1"), want: 202}, // retry must not type again
				{tick: true},                 // pane seen working: settled
				{post: yes("a1"), want: 200}, // now reported delivered, still no resend
			},
			wantTyped: 1,
		},
		{
			name: "verification unavailable: no false success",
			pane: &simPane{blocked: true, sendErr: true, lag: 5, listFailFrom: 2},
			steps: []step{
				{post: yes("a1"), want: 202}, // send errored and herdr can't be asked
				{post: yes("a1"), want: 503}, // still unreachable: refuse, don't send
			},
			wantTyped: 1,
		},
		{
			name: "new id while an earlier answer is unconfirmed",
			pane: &simPane{blocked: true, sendErr: true, lag: 5},
			steps: []step{
				{post: yes("a1"), want: 202},
				{post: yes("a2"), want: 202}, // e.g. the page reloaded and minted a new id
			},
			wantTyped: 1,
		},
		{
			name: "user forces a resend after checking",
			pane: &simPane{blocked: true, sendRefuses: true},
			steps: []step{
				{post: yes("a1"), want: 202}, // herdr errored; we can't know it typed nothing
				{setup: func(p *simPane) { p.sendRefuses = false }},
				{post: `{"text":"yes","id":"a2","force":true}`, want: 200},
				{post: yes("a2"), want: 200},
			},
			wantTyped: 1,
		},
		{
			name: "id reused for another agent",
			pane: &simPane{blocked: true},
			steps: []step{
				{post: yes("a1"), want: 200},
				{setup: func(p *simPane) { p.key = "w9:p9"; p.blocked = true }},
				{post: yes("a1"), want: 409},
			},
			wantTyped: 1,
		},
		{
			name: "older client without an id still works",
			pane: &simPane{blocked: true},
			steps: []step{
				{post: `{"text":"yes"}`, want: 200},
			},
			wantTyped: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pane := tc.pane
			pane.key = key
			s := &Server{agents: pane}
			s.testAgentNotifyFn = func() {}
			st := agentState{blocked: map[string]BlockedAgent{}, misses: map[string]int{}}

			for i, sp := range tc.steps {
				if sp.setup != nil {
					pane.set(sp.setup)
				}
				if sp.tick {
					st = s.tickAgents(context.Background(), st)
				}
				if sp.post == "" {
					continue
				}
				pane.mu.Lock()
				k := pane.key
				pane.mu.Unlock()
				code, body := postAnswer(s, k, sp.post)
				if code != sp.want {
					t.Errorf("step %d: POST %s → %d %v, want %d", i, sp.post, code, body, sp.want)
				}
				if code == 200 && body["status"] != "delivered" {
					t.Errorf("step %d: 200 without status=delivered: %v", i, body)
				}
				if code == 202 && body["status"] != "unconfirmed" {
					t.Errorf("step %d: 202 without status=unconfirmed: %v", i, body)
				}
			}
			if got := len(pane.typed); got != tc.wantTyped {
				t.Errorf("typed into terminal %d times %q, want %d", got, pane.typed, tc.wantTyped)
			}
		})
	}
}

// TestAnswerDoubleTap: two simultaneous sends of the same answer type it once.
func TestAnswerDoubleTap(t *testing.T) {
	pane := &simPane{key: "w1:p1", blocked: true, lag: 2}
	s := &Server{agents: pane}
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i], _ = postAnswer(s, "w1:p1", `{"text":"yes","id":"tap1"}`)
		}(i)
	}
	wg.Wait()
	if len(pane.typed) != 1 {
		t.Fatalf("typed %d times, want 1 (codes %v)", len(pane.typed), codes)
	}
	if codes[0] != 200 || codes[1] != 200 {
		t.Errorf("codes = %v, want both 200", codes)
	}
}

func TestAnswerRejectsBadID(t *testing.T) {
	pane := &simPane{key: "w1:p1", blocked: true}
	s := &Server{agents: pane}
	code, _ := postAnswer(s, "w1:p1", `{"text":"yes","id":"bad id!"}`)
	if code != 400 || len(pane.typed) != 0 {
		t.Fatalf("code=%d typed=%d, want 400/0", code, len(pane.typed))
	}
}
