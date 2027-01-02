package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/checkoutsource"
	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/store"
	"github.com/TaylorFinklea/harness-deck/internal/thread"
	"github.com/TaylorFinklea/harness-deck/internal/threadgate"
)

const threadQuestions = `{"schema":"harness-deck/report@1","id":"seeds","project":"garden","title":"Seeds","status":"awaiting-review","verdict":"Pick one.",
"blocks":[{"type":"markdown","markdown":"Two seed lists."},{"type":"ask","id":"list","prompt":"Which list?","mode":"text"}]}`

// A link leads to the very question that Thread read, or there is none.
func TestThreadLinksToTheExactQuestion(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) string {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	one, two := filepath.Join(root, "one/garden"), filepath.Join(root, "two/garden")
	for _, dir := range []string{"one/garden", "two/garden"} { // a worktree holds the same report
		write(dir+"/.docs/ai/STATUS.md", "# Garden\n")
		write(dir+"/.harness/reports/seeds/report.json", threadQuestions)
	}
	s := newTestServerFull(t, config.Config{CentralDir: filepath.Join(root, "central"), Projects: []string{one, two}, Port: 7420, Bind: "127.0.0.1"})
	s.tick(watchState{})
	e := s.store.Entries()
	if len(e) != 1 {
		t.Fatalf("%+v", e)
	}
	shown, hidden := one, two
	if strings.HasPrefix(e[0].Path, two) {
		shown, hidden = two, one
	}
	rep, _, err := s.store.Get("garden", "seeds")
	if err != nil {
		t.Fatal(err)
	}
	list, seeds := manifest.Asked(rep.Blocks[1]), thread.RunKey("reports/seeds/report.json", "garden", "seeds")
	folder := filepath.Join(shown, ".harness")
	link := s.threadReport(folder, seeds, 2, list)
	before, seal, ok := strings.Cut(strings.TrimSuffix(link, "#sec-2"), "?thread=")
	if before != "http://127.0.0.1:7420/r/garden/seeds" || !ok || len(seal) != 64 || !strings.HasSuffix(link, "#sec-2") {
		t.Error(link)
	}
	// open follows a link as a browser does.
	open := func(link string) *httptest.ResponseRecorder {
		t.Helper()
		u, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, u.RequestURI(), nil))
		return w
	}
	if w := open(link); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Which list?") {
		t.Error(w.Code)
	}
	for name, link := range map[string]string{
		"another section": s.threadReport(folder, seeds, 1, list),
		"other words":     s.threadReport(folder, seeds, 2, strings.Repeat("0", 64)),
		"no seal":         "/r/garden/seeds?thread=",
	} {
		if w := open(link); w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "list") {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	for name, got := range map[string]string{
		"a copy that Deck does not show": s.threadReport(filepath.Join(hidden, ".harness"), seeds, 2, list),
		"no question":                    s.threadReport(folder, seeds, 0, list),
		"no words":                       s.threadReport(folder, seeds, 2, ""),
		"another report":                 s.threadReport(folder, thread.RunKey("reports/seeds/report.json", "garden", "beans"), 2, list),
		"another project":                s.threadReport(folder, thread.RunKey("reports/seeds/report.json", "beans", "seeds"), 2, list),
		"another place":                  s.threadReport(folder, thread.RunKey("backup/seeds/report.json", "garden", "seeds"), 2, list),
		"a folder with a longer name":    s.threadReport(filepath.Join(shown+"-old", ".harness"), seeds, 2, list),
	} {
		if got != "" {
			t.Errorf("%s: %s", name, got)
		}
	}
	// Someone else's report in the same folder is not the one that Thread read there.
	other := write(strings.TrimPrefix(shown, root)+"/.harness/reports/other/report.json", strings.Replace(threadQuestions, `"project":"garden"`, `"project":"other"`, 1))
	s.tick(watchState{})
	if got := s.threadReport(folder, seeds, 2, list); len(s.store.Entries()) != 2 || got != link {
		t.Errorf("%d reports, %s", len(s.store.Entries()), got)
	}
	if err := os.RemoveAll(filepath.Dir(other)); err != nil {
		t.Fatal(err)
	}
	s.tick(watchState{})
	// Neither is a newer copy in the same project, which Deck shows instead.
	backup := write(strings.TrimPrefix(shown, root)+"/.harness/backup/seeds/report.json", strings.Replace(threadQuestions, `"title":"`, `"title":"Copy of `, 1))
	if err := os.Chtimes(backup, time.Now().Add(time.Minute), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	s.tick(watchState{})
	if e := s.store.Entries(); len(e) != 1 || e[0].Path != backup {
		t.Fatalf("Deck has to show the copy here: %+v", e)
	}
	if got := s.threadReport(folder, seeds, 2, list); got != "" {
		t.Errorf("an answer would go to a copy: %s", got)
	}
	// Nor if the copy is only a link to the same file, because answers are kept beside the link.
	original := filepath.Join(shown, ".harness/reports/seeds/report.json")
	if err := errors.Join(os.Remove(backup), os.Symlink(original, backup)); err != nil {
		t.Fatal(err)
	}
	copied := store.Entry{Project: "garden", Run: "seeds", Source: "project", Dir: filepath.Dir(backup), Path: backup}
	if threadMeant(rep, copied, seal) || !threadMeant(rep, e[0], seal) {
		t.Error("a link to the report is not its place")
	}
	if err := os.RemoveAll(filepath.Dir(backup)); err != nil {
		t.Fatal(err)
	}
	s.tick(watchState{})
	if got := s.threadReport(folder, seeds, 2, list); got != link {
		t.Error(got)
	}
	facts, err := checkoutsource.Collect(t.Context(), shown, checkoutsource.Interval{From: time.Now().Add(-time.Hour), Until: time.Now()})
	if err != nil || len(facts.Reports) != 1 || len(facts.Reports[0].Questions) != 1 || facts.Reports[0].Questions[0].Asked != list || facts.Reports[0].Questions[0].Section != 2 {
		t.Fatalf("both have to call the same question the same: %v, %+v, %+v", err, facts.Reports, facts.Gaps)
	}
	page := httptest.NewRecorder()
	s.Handler().ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/r/garden/seeds", nil))
	if !strings.Contains(page.Body.String(), `id="sec-2" data-block-id="list"`) {
		t.Error("the report page names its sections in another way now")
	}
	// The same block asks something else now. Thread shows the old words until the next
	// check, so it must not lead there.
	file := strings.TrimPrefix(shown, root) + "/.harness/reports/seeds/report.json"
	// answer sends what the page that a link opened would send.
	answer := func(query string) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/r/garden/seeds/respond"+query, strings.NewReader(fmt.Sprintf(`{"block":"list","value":"CANARY","asked":%q}`, list)))
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w.Code
	}
	kept := func() bool {
		_, err := os.Stat(filepath.Join(shown, ".harness/reports/seeds/responses.json"))
		return err == nil
	}
	write(file, strings.Replace(threadQuestions, "Which list?", "Delete the old lists?", 1))
	if w := open(link); w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "Delete") || !strings.Contains(w.Body.String(), `<a href="/r/garden/seeds">`) {
		t.Errorf("it opened a question that Thread never showed: %d, %s", w.Code, w.Body)
	}
	if code := answer("?thread=" + seal); code != http.StatusConflict || kept() {
		t.Errorf("an answer from an open page went to other words: %d", code)
	}
	twin := strings.Replace(threadQuestions, `{"type":"markdown","markdown":"Two seed lists."}`, `{"type":"ask","id":"list","mode":"text","prompt":"Sell the garden?"}`, 1)
	write(file, twin)
	if code := answer("?thread=" + seal); code != http.StatusConflict || kept() {
		t.Errorf("one answer would settle two questions: %d", code)
	}
	write(file, strings.Replace(threadQuestions, `"id":"list"`, `"id":"shelf"`, 1))
	if code := answer("?thread=" + seal); code != http.StatusConflict || kept() {
		t.Errorf("a question that is gone has changed too: %d", code)
	}
	write(file, strings.Replace(threadQuestions, `"id":"seeds"`, `"id":"beans"`, 1)) // not looked at again yet
	if w := open(link); w.Code != http.StatusConflict {
		t.Errorf("it opened another run: %d", w.Code)
	}
	write(file, threadQuestions)
	if code := answer("?thread=" + seal); code != http.StatusOK || !kept() {
		t.Error(code)
	}
	if code := answer(""); code != http.StatusOK {
		t.Errorf("without a link from Thread nothing changes: %d", code)
	}
	if w := open(link); w.Code != http.StatusOK {
		t.Error(w.Code)
	}
	// An equal report in Deck's own folder comes first from now on. An answer would go there.
	write("central/garden/seeds/report.json", threadQuestions)
	s.tick(watchState{})
	if e := s.store.Entries(); len(e) != 1 || e[0].Source != "central" {
		t.Fatalf("%+v", e)
	}
	if w := open(link); w.Code != http.StatusConflict {
		t.Errorf("it opened another report of the same name: %d", w.Code)
	}
	if got := s.threadReport(folder, seeds, 2, list); got != "" {
		t.Error(got)
	}
	if w := open("/r/garden/seeds"); w.Code != http.StatusOK {
		t.Errorf("without a link from Thread nothing changes: %d", w.Code)
	}
}

// Thread asks for a link while its state is locked, so nothing that happened to a report
// since may hold that up.
func TestThreadLinksWithoutReadingAReport(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	garden := filepath.Join(root, "garden")
	path := filepath.Join(garden, ".harness/reports/seeds/report.json")
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.MkdirAll(filepath.Join(garden, ".docs/ai"), 0o755), os.WriteFile(path, []byte(threadQuestions), 0o600)); err != nil {
		t.Fatal(err)
	}
	s := newTestServerFull(t, config.Config{CentralDir: filepath.Join(root, "central"), Projects: []string{garden}, Port: 7420, Bind: "127.0.0.1"})
	s.tick(watchState{})
	if err := errors.Join(os.Remove(path), syscall.Mkfifo(path, 0o600)); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	go func() {
		got <- s.threadReport(filepath.Join(garden, ".harness"), thread.RunKey("reports/seeds/report.json", "garden", "seeds"), 2, "words")
	}()
	select {
	case link := <-got:
		if link == "" {
			t.Error("the report is still listed")
		}
	case <-time.After(5 * time.Second):
		t.Error("it waits for a report that never ends")
	}
}

func TestThreadForgetsWhileItIsOff(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	garden, dir := filepath.Join(root, "garden"), filepath.Join(root, "Thread")
	if err := os.MkdirAll(filepath.Join(garden, ".docs/ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(garden, ".docs/ai/STATUS.md"), []byte("# Garden\nAs of 2026-10-01\n## Needs you\n- Choose the CANARY seeds\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	cfg.CentralDir, cfg.Thread.Dir = filepath.Join(root, "central"), dir
	s := newTestServerFull(t, cfg)
	expire := func() {
		ctx, stop := context.WithCancel(t.Context())
		stop() // it looks once before it waits
		s.expireThread(ctx)
	}
	expire()
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Error("it made a folder while Thread is off")
	}
	long := time.Now().Add(-100 * 24 * time.Hour)
	app := &thread.App{Dir: dir, Now: func() time.Time { return long }}
	if err := app.Add(thread.Enrollment{Name: "Garden", Checkouts: []string{garden}}); err != nil {
		t.Fatal(err)
	}
	if err := app.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	kept := func() string { data, _ := os.ReadFile(filepath.Join(dir, thread.StateName)); return string(data) }
	if !strings.Contains(kept(), "CANARY") {
		t.Fatal("nothing was kept in the first place")
	}
	if expire(); strings.Contains(kept(), "CANARY") {
		t.Error("it stayed")
	}
}

// Thread waits for a folder that an old process still holds, and nothing of it can be
// reached through the dashboard.
func TestThreadStartsOnceItsFolderIsFree(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "thread") // the path of a socket has to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	ask := func() (file string, err error) {
		for range 100 {
			if file, err = threadgate.Ask(t.Context(), dir); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		return file, err
	}
	held, leave := context.WithCancel(t.Context())
	gone := make(chan struct{})
	go func() { thread.Serve(held, &thread.App{Dir: dir}); close(gone) }()
	if _, err := ask(); err != nil {
		t.Fatal(err)
	}

	threadRetry = 20 * time.Millisecond
	var cfg config.Config
	cfg.CentralDir, cfg.Thread.Enabled, cfg.Thread.Dir = t.TempDir(), true, dir
	s := newTestServerFull(t, cfg)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.serveThread(ctx); close(done) }()
	time.Sleep(100 * time.Millisecond)
	leave()
	<-gone
	file, err := ask()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Error(err)
	}
	for _, path := range []string{"/thread", "/api/thread", "/api/view", "/api/session", "/api/act", "/api/live"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader("{}")))
			if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: %d", method, path, w.Code)
			}
		}
	}
	stop()
	<-done
	if _, err := threadgate.Ask(t.Context(), dir); err != threadgate.ErrClosed {
		t.Error(err)
	}
}

func TestThreadIsOffByDefault(t *testing.T) {
	cfg := config.Default()
	if cfg.Thread.Enabled {
		t.Error("it is on")
	}
}

func TestDeckFolderLinkOpensOnlyItsCopy(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	central := filepath.Join(root, "real", "central")
	link := filepath.Join(root, "link")
	dir := filepath.Join(central, "garden")
	file := filepath.Join(dir, "seeds/report.json")
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0700), os.Symlink(filepath.Dir(central), link), os.WriteFile(file, []byte(threadQuestions), 0600)); err != nil {
		t.Fatal(err)
	}
	s := newTestServerFull(t, config.Config{CentralDir: filepath.Join(link, "central"), Port: 7420, Bind: "127.0.0.1"})
	s.tick(watchState{})
	rep, _, err := s.store.Get("garden", "seeds")
	if err != nil {
		t.Fatal(err)
	}
	run := thread.RunKey("seeds/report.json", "garden", "seeds")
	asked := manifest.Asked(rep.Blocks[1])
	addr := s.threadReport(dir, run, 2, asked)
	if !strings.HasSuffix(addr, "#sec-2") || s.threadReport(dir+"-other", run, 2, asked) != "" {
		t.Fatalf("wrong link %q", addr)
	}
	u, err := url.Parse(addr)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, u.RequestURI(), nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Which list?") {
		t.Error(w.Code, w.Body.String())
	}
}
