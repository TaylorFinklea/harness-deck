package alerts

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	return New(t.TempDir())
}

func TestRaiseDedupesByKey(t *testing.T) {
	s := newStore(t)
	r1, err := s.Raise(RaiseInput{Project: "homelab", Title: "Backup failed", Source: "cron"})
	if err != nil {
		t.Fatal(err)
	}
	if !r1.Created || r1.Alert.Count != 1 || r1.Alert.State != StateOpen || r1.Alert.Severity != SeverityWarning {
		t.Fatalf("first raise: %+v", r1)
	}
	if r1.Alert.Key != "backup-failed" {
		t.Errorf("derived key = %q", r1.Alert.Key)
	}
	r2, err := s.Raise(RaiseInput{Project: "homelab", Title: "Backup failed again", Key: "backup-failed", Severity: "critical"})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Created || r2.Alert.ID != r1.Alert.ID || r2.Alert.Count != 2 || r2.Alert.Severity != SeverityCritical {
		t.Fatalf("second raise should bump the first: %+v", r2)
	}
	list, _ := s.List(Filter{})
	if len(list) != 1 {
		t.Fatalf("want 1 alert, got %d", len(list))
	}
}

func TestRaiseReopensResolved(t *testing.T) {
	s := newStore(t)
	r1, _ := s.Raise(RaiseInput{Project: "p", Title: "Disk full"})
	if _, err := s.Apply("p", r1.Alert.ID, Change{Action: "resolve", By: ByUser}); err != nil {
		t.Fatal(err)
	}
	r2, err := s.Raise(RaiseInput{Project: "p", Title: "Disk full"})
	if err != nil {
		t.Fatal(err)
	}
	if !r2.Reopened || r2.Alert.State != StateOpen || r2.Alert.ResolvedAt != nil {
		t.Fatalf("raise on resolved should reopen: %+v", r2)
	}
}

func TestRaiseValidates(t *testing.T) {
	s := newStore(t)
	for _, in := range []RaiseInput{
		{Project: "../etc", Title: "x"},
		{Project: "p", Title: "  "},
		{Project: "p", Title: "x", Severity: "urgent"},
		{Project: "p", Title: strings.Repeat("x", 300)},
	} {
		if _, err := s.Raise(in); err == nil {
			t.Errorf("Raise(%+v) should fail", in)
		}
	}
}

func TestApplyIsIdempotentByRequestID(t *testing.T) {
	s := newStore(t)
	r, _ := s.Raise(RaiseInput{Project: "p", Title: "x"})
	c := Change{RequestID: "req-1", By: ByUser, Kind: KindInstruction, Text: "fix it"}
	res1, err := s.Apply("p", r.Alert.ID, c)
	if err != nil || !res1.Applied {
		t.Fatalf("first apply: %+v %v", res1, err)
	}
	res2, err := s.Apply("p", r.Alert.ID, c)
	if err != nil || res2.Applied {
		t.Fatalf("retry should be a no-op: %+v %v", res2, err)
	}
	a, _ := s.Get("p", r.Alert.ID)
	if len(a.Notes) != 1 {
		t.Fatalf("want 1 note after a retry, got %d", len(a.Notes))
	}
}

func TestOnlyUserLeavesInstructions(t *testing.T) {
	s := newStore(t)
	r, _ := s.Raise(RaiseInput{Project: "p", Title: "x"})
	if _, err := s.Apply("p", r.Alert.ID, Change{By: ByAgent, Kind: KindInstruction, Text: "rm -rf"}); err == nil {
		t.Fatal("an agent instruction must be refused")
	}
}

func TestAckResolveAndInstructionReopens(t *testing.T) {
	s := newStore(t)
	r, _ := s.Raise(RaiseInput{Project: "p", Title: "x"})
	id := r.Alert.ID
	res, _ := s.Apply("p", id, Change{Action: "ack", By: ByUser})
	if res.Alert.State != StateAcked || res.Alert.AckedAt == nil {
		t.Fatalf("ack: %+v", res.Alert)
	}
	res, _ = s.Apply("p", id, Change{Action: "resolve", By: ByUser, Text: "done"})
	if res.Alert.State != StateResolved || res.Note == nil {
		t.Fatalf("resolve: %+v", res.Alert)
	}
	res, _ = s.Apply("p", id, Change{By: ByUser, Kind: KindInstruction, Text: "do it again"})
	if res.Alert.State != StateOpen {
		t.Fatalf("instruction should reopen: %s", res.Alert.State)
	}
}

func TestInboxAdvancesCursor(t *testing.T) {
	s := newStore(t)
	r, _ := s.Raise(RaiseInput{Project: "p", Title: "x", Source: "claude-code:check"})
	other, _ := s.Raise(RaiseInput{Project: "q", Title: "y"})
	_, _ = s.Apply("p", r.Alert.ID, Change{By: ByUser, Kind: KindComment, Text: "fyi"})
	_, _ = s.Apply("p", r.Alert.ID, Change{By: ByUser, Kind: KindInstruction, Text: "restart it"})
	_, _ = s.Apply("q", other.Alert.ID, Change{By: ByUser, Kind: KindInstruction, Text: "other"})

	peek, _ := s.Inbox(Filter{Project: "p"}, "test", true)
	if len(peek) != 1 || len(peek[0].Instructions) != 1 || peek[0].Instructions[0].Text != "restart it" {
		t.Fatalf("peek: %+v", peek)
	}
	got, _ := s.Inbox(Filter{Source: "claude-code:*"}, "test", false)
	if len(got) != 1 || got[0].ID != r.Alert.ID {
		t.Fatalf("inbox: %+v", got)
	}
	again, _ := s.Inbox(Filter{Project: "p"}, "test", false)
	if len(again) != 0 {
		t.Fatalf("cursor did not advance: %+v", again)
	}
	q, _ := s.Inbox(Filter{Project: "q"}, "test", false)
	if len(q) != 1 {
		t.Fatalf("other project's instruction should still be pending: %+v", q)
	}
}

func TestListOrder(t *testing.T) {
	s := newStore(t)
	info, _ := s.Raise(RaiseInput{Project: "p", Title: "info", Severity: "info"})
	crit, _ := s.Raise(RaiseInput{Project: "p", Title: "crit", Severity: "critical"})
	done, _ := s.Raise(RaiseInput{Project: "p", Title: "done", Severity: "critical"})
	_, _ = s.Apply("p", done.Alert.ID, Change{Action: "resolve", By: ByUser})
	list, _ := s.List(Filter{})
	if len(list) != 3 || list[0].ID != crit.Alert.ID || list[1].ID != info.Alert.ID || list[2].ID != done.Alert.ID {
		t.Fatalf("order: %v %v %v", list[0].Title, list[1].Title, list[2].Title)
	}
	active, _ := s.List(Filter{Active: true})
	if len(active) != 2 {
		t.Fatalf("active filter: %d", len(active))
	}
}

func TestSignatureChanges(t *testing.T) {
	s := newStore(t)
	before := s.Signature()
	_, _ = s.Raise(RaiseInput{Project: "p", Title: "x"})
	if s.Signature() == before {
		t.Fatal("signature should change after a raise")
	}
}

func TestConcurrentApply(t *testing.T) {
	s := newStore(t)
	r, _ := s.Raise(RaiseInput{Project: "p", Title: "x"})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = s.Apply("p", r.Alert.ID, Change{By: ByAgent, Text: "note"})
		}(i)
	}
	wg.Wait()
	a, _ := s.Get("p", r.Alert.ID)
	if len(a.Notes) != 20 {
		t.Fatalf("lost notes under concurrency: %d", len(a.Notes))
	}
}

func TestFixerMatches(t *testing.T) {
	a := Alert{Project: "homelab", Source: "claude-code:backup"}
	cases := []struct {
		f    Fixer
		want bool
	}{
		{Fixer{}, true},
		{Fixer{Projects: []string{"homelab"}}, true},
		{Fixer{Projects: []string{"other"}}, false},
		{Fixer{Sources: []string{"claude-code:*"}}, true},
		{Fixer{Sources: []string{"codex"}}, false},
	}
	for _, c := range cases {
		if got := c.f.Matches(a); got != c.want {
			t.Errorf("%+v.Matches = %v", c.f, got)
		}
	}
	if (Fixer{Name: "x"}).Validate() == nil || (Fixer{Command: []string{"claude"}}).Validate() == nil {
		t.Error("Validate should require name and command")
	}
}

func TestRunnerStartsFixerAndRecordsResult(t *testing.T) {
	s := newStore(t)
	r, _ := s.Raise(RaiseInput{Project: "p", Title: "Backup failed"})
	id := r.Alert.ID
	_, _ = s.Apply("p", id, Change{By: ByUser, Kind: KindInstruction, Text: "clear the lock"})

	type call struct {
		dir  string
		args []string
		env  []string
	}
	calls := make(chan call, 4)
	release := make(chan struct{})
	runner := &Runner{
		Store:  s,
		Fixers: []Fixer{{Name: "claude", Command: []string{"claude", "-p", "{prompt}", "--id={alert_id}"}}},
		ProjectDir: func(p string) string {
			return "/repos/" + p
		},
		Bin: "hdeck",
		exec: func(_ context.Context, _ Fixer, dir string, args, env []string, _ string) (int, error) {
			calls <- call{dir, args, env}
			<-release
			return 0, nil
		},
	}
	name, err := runner.Start("p", id)
	if err != nil || name != "claude" {
		t.Fatalf("Start: %q %v", name, err)
	}
	c := <-calls
	if c.dir != "/repos/p" || c.args[0] != "claude" || !strings.Contains(c.args[2], "clear the lock") || c.args[3] != "--id="+id {
		t.Fatalf("bad call: %+v", c)
	}
	if !strings.Contains(c.args[2], "hdeck alert resolve --project p --id "+id) {
		t.Errorf("prompt should explain how to report back:\n%s", c.args[2])
	}
	// A second Start while running is a no-op.
	if n, _ := runner.Start("p", id); n != "" {
		t.Errorf("second Start while running should not launch, got %q", n)
	}
	a, _ := s.Get("p", id)
	if !a.Fixer.Running() || len(a.Pending()) != 0 {
		t.Fatalf("fixer should be running and the instruction delivered: %+v", a.Fixer)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		a, _ = s.Get("p", id)
		if a.Fixer != nil && a.Fixer.Finished != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixer result never recorded")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a.Fixer.Exit == nil || *a.Fixer.Exit != 0 {
		t.Errorf("exit not recorded: %+v", a.Fixer)
	}
}

func TestRunnerWithoutMatchOrDirDoesNothing(t *testing.T) {
	s := newStore(t)
	r, _ := s.Raise(RaiseInput{Project: "p", Title: "x"})
	_, _ = s.Apply("p", r.Alert.ID, Change{By: ByUser, Kind: KindInstruction, Text: "go"})
	runner := &Runner{Store: s, Fixers: []Fixer{{Name: "f", Projects: []string{"other"}, Command: []string{"true"}}}}
	if n, _ := runner.Start("p", r.Alert.ID); n != "" {
		t.Fatalf("non-matching fixer started: %q", n)
	}
	runner.Fixers[0].Projects = nil
	if n, _ := runner.Start("p", r.Alert.ID); n != "" {
		t.Fatalf("fixer without a dir started: %q", n)
	}
	a, _ := s.Get("p", r.Alert.ID)
	if len(a.Pending()) != 1 {
		t.Fatal("instruction should stay pending when no fixer ran")
	}
}

func TestClaimIsExclusiveWithInbox(t *testing.T) {
	s := newStore(t)
	r, _ := s.Raise(RaiseInput{Project: "p", Title: "x"})
	_, _ = s.Apply("p", r.Alert.ID, Change{By: ByUser, Kind: KindInstruction, Text: "do it"})
	got, _ := s.Inbox(Filter{Project: "p"}, "hook", false)
	if len(got) != 1 {
		t.Fatalf("inbox: %+v", got)
	}
	_, claimed, err := s.Claim("p", r.Alert.ID, "fixer")
	if err != nil || len(claimed) != 0 {
		t.Fatalf("claim after inbox must get nothing: %v %v", claimed, err)
	}
}

func TestRunnerDoesNotRunInstructionsClaimedElsewhere(t *testing.T) {
	s := newStore(t)
	r, _ := s.Raise(RaiseInput{Project: "p", Title: "x"})
	_, _ = s.Apply("p", r.Alert.ID, Change{By: ByUser, Kind: KindInstruction, Text: "go"})
	ran := false
	runner := &Runner{
		Store:  s,
		Fixers: []Fixer{{Name: "f", Command: []string{"true"}}},
		// A hook picks the instruction up while the runner resolves the dir.
		ProjectDir: func(string) string { _, _ = s.Inbox(Filter{Project: "p"}, "hook", false); return "/tmp" },
		exec: func(context.Context, Fixer, string, []string, []string, string) (int, error) {
			ran = true
			return 0, nil
		},
	}
	if n, err := runner.Start("p", r.Alert.ID); n != "" || err != nil {
		t.Fatalf("fixer started for an instruction a hook already took: %q %v", n, err)
	}
	time.Sleep(50 * time.Millisecond)
	if ran {
		t.Fatal("fixer command ran")
	}
}
