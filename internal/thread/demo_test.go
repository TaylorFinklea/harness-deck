package thread

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/threadsource"
)

// TestDemo writes a whole invented home folder, to try Thread by hand. Run Harness Deck
// with HOME set to it. With THREAD_DEMO_NEXT set, the leads and the boards there move on.
//
//	THREAD_DEMO=/tmp/demo go test ./internal/thread -run TestDemo
func TestDemo(t *testing.T) {
	root := os.Getenv("THREAD_DEMO")
	if root == "" {
		t.Skip("set THREAD_DEMO to an empty folder")
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	next, begun := os.Getenv("THREAD_DEMO_NEXT") != "", filepath.Join(root, "begun")
	now := time.Now().Round(0)
	base := now
	if data, err := os.ReadFile(begun); err == nil {
		if base, err = time.Parse(time.RFC3339Nano, string(data)); err != nil {
			t.Fatal(err)
		}
	} else if next {
		t.Fatal("run it without THREAD_DEMO_NEXT first")
	}
	w := &world{t: t, root: root, at: now, app: &App{Dir: filepath.Join(root, ".harness/thread"), Home: root, Read: threadsource.Read}}
	w.write(begun, base.Format(time.RFC3339Nano))
	git := func(dir string, at time.Time, args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Demo", "-c", "user.email=demo@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_DATE="+at.Format(time.RFC3339), "GIT_COMMITTER_DATE="+at.Format(time.RFC3339))
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	names := []string{"Orchard", "Tide Tables Exporter", "Paper Lantern", "Moon Garden", "Workshop 7-9", "HouseLedger", "Kite Log", "Bread Timer", "Harbor Radio", "Snow Report", "Tea Ledger", "Night Bus"}
	for _, name := range names {
		w.conf = append(w.conf, Enrollment{Name: name, Checkouts: []string{w.checkout(name)}})
	}
	w.conf[0].Checkouts = append(w.conf[0].Checkouts, w.checkout("orchard phone"))
	day := func(n int) string { return base.AddDate(0, 0, -n).Format(time.DateOnly) }
	ago := func(d time.Duration) time.Time { return base.Add(-d) }

	orchard := "## App\n### [now] Guided planting\n### [later] Shared lists\n## Needs you\n- Choose the launch price. The price page waits for one amount.\n## Not verified\n- Season picker on an older phone\n"
	tide := "## Export\n### [now] Yearly archive\n## Needs you\n- Pick the archive format. CSV opens everywhere, and SQLite keeps the station names.\n"
	if !next {
		w.board(0, day(1), orchard)
		w.boardIn(w.conf[0].Checkouts[1], day(21), "## Needs you\n- Confirm the test group. Six people said yes.\n")
		w.board(1, day(1), tide)
		w.board(2, day(2), "## Site\n### [now] Case study pages\n## Needs you\n- Send the two missing photos for the river page.\n## Recently delivered\n- "+day(2)+" Two missing photos for the river page sent\n")
		w.board(3, day(1), "## Book\n### [next] Write chapter four\n## Needs you\n- Approve the chapter four outline. It has five scenes and ends at the pond.\n")
		w.board(4, day(29), "## Room\n### [now] Door lights\n## Needs you\n- Choose the dimmer for the door lights. The wall box fits a slide or a dial.\n- Return the borrowed ladder\n- Confirm the fuse rating\n")
		w.board(5, day(2), "## App\n### [now] Receipts\n## Needs you\n- Rename the export folder. The current name still says test.\n")
		for i, board := range []string{
			"## App\n### [now] Wind chart\n## Needs you\n- Pick the beach for the first test flight\n## Recently delivered\n- " + day(1) + " Flight list sorted by wind\n- " + day(3) + " Map of launch spots\n",
			"## Timer\n### [now] Two loaves at once\n## Recently delivered\n- " + day(1) + " Proofing alarm works with the screen off\n## Not verified\n- Alarm volume on an older phone\n",
			"## Radio\n### [next] Tide warnings\n## Needs you\n- Approve the new station sign. It has the lighthouse in blue.\n## Recently delivered\n- " + day(2) + " Evening schedule published\n",
			"## Site\n### [now] Lift map\n## Recently delivered\n- " + day(4) + " Snow depth updates every hour\n",
			"## App\n### [later] Brewing notes\n## Needs you\n- Name the spring blend\n- Choose a label. Two drafts are ready.\n",
			"## Map\n### [now] Stop names in two languages\n## Recently delivered\n- " + day(1) + " Late routes drawn\n- " + day(2) + " Stops near the river corrected\n",
		} {
			w.board(6+i, day(1+i%3), board)
		}
		w.write(filepath.Join(w.conf[5].Checkouts[0], ".harness/reports/receipts/report.json"), fmt.Sprintf(`{"schema":"harness-deck/report@1","id":"receipts","project":"houseledger","harness":"codex","title":"Where old receipts go","status":"awaiting-review","created":%q,"verdict":"Two places work. The choice is yours.","blocks":[{"type":"decision","id":"keep","prompt":"Keep old receipts on this Mac or in the shared drive?","a":{"tag":"mac","title":"This Mac"},"b":{"tag":"drive","title":"Shared drive"}}]}`, ago(20*time.Hour).Format(time.RFC3339)))
	} else {
		w.board(0, now.Format(time.DateOnly), strings.Replace(orchard, "[later] Shared lists", "[now] Shared lists", 1))
		w.board(1, now.Format(time.DateOnly), strings.Replace(tide, "Pick the archive format.", "Pick the archive format for the 2028 file.", 1))
	}

	talk := func(n int) *session {
		s := w.session(n, ago(50*time.Hour))
		w.app.Host = ""
		return s
	}
	o, i, l, h := talk(0), talk(1), talk(2), talk(5)
	o.say(ago(49*time.Hour), "user", "Don't publish the planting guide yet. The photos still need captions.")
	o.say(ago(17*time.Hour), final, "The season picker works offline. Older phones are untested.")
	o.say(ago(80*time.Minute), final, "The planting guide was published. It is on the public site.")
	o.say(ago(48*time.Minute), final, "Can you unlock the older test phone? The season picker test waits for it.")
	i.say(ago(22*time.Hour), final, "Monthly exports finished in four seconds.")
	i.say(ago(18*time.Hour), final, "The yearly archive failed on leap days. The 2024 file stops at February 28.")
	l.say(ago(100*time.Minute), final, "Should I open the first case study with the workshop cover?")
	h.say(ago(23*time.Hour), final, "Correction: the December total was off by one receipt. It has all 41 now.")
	if next {
		i.say(now.Add(-20*time.Second), final, "The yearly archive failed again on leap days. The 2028 file has the same gap.")
		o.say(now.Add(-15*time.Second), "user", "The older test phone is open now.")
		o.say(now.Add(-10*time.Second), final, "Thanks. The older test phone unlock is complete.")
	}
	for _, s := range []*session{o, i, l, h} {
		s.save()
	}
	if next {
		return
	}
	for i, e := range w.conf {
		for _, dir := range e.Checkouts {
			at := ago([]time.Duration{20, 22, 40, 26, 29 * 24, 44}[i%6] * time.Hour)
			if i > 5 {
				at = ago(time.Duration(3+i) * time.Hour)
			}
			git(dir, at, "init", "-q", "-b", "main")
			git(dir, at, "add", "-A")
			git(dir, at, "commit", "-q", "-m", "Bring the board up to date")
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(w.app.Dir), 0o700), w.app.Add(e)); err != nil {
			t.Fatal(err)
		}
	}
	port := 7533
	conf, _ := json.MarshalIndent(map[string]any{"port": port, "bind": "127.0.0.1", "scan_roots": []string{filepath.Join(root, "code")}, "thread": map[string]any{"enabled": true}}, "", "  ")
	w.write(filepath.Join(root, ".config/harness-deck/config.json"), string(conf))
	t.Logf("HOME=%s harness-deck serve", root)
}
