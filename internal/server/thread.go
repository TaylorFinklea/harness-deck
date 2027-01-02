package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/connect"
	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/store"
	"github.com/TaylorFinklea/harness-deck/internal/thread"
	"github.com/TaylorFinklea/harness-deck/internal/threadsource"
)

// serveThread runs Thread next to the dashboard. It has its own listener on this
// computer, so no route of the dashboard, a phone or a peer leads to it. A Thread that
// cannot start never stops the dashboard. It tries again, because during a restart the
// old process may hold the folder for a moment.
func (s *Server) serveThread(ctx context.Context) {
	app := &thread.App{Dir: s.cfg.ThreadDir(), CentralDir: config.Expand(s.cfg.CentralDir), Read: threadsource.Read, Report: s.threadReport}
	last := ""
	for ctx.Err() == nil {
		if err := thread.Serve(ctx, app); err != nil && ctx.Err() == nil && err.Error() != last {
			last = err.Error()
			log.Printf("harness-deck: thread: %v. Thread is closed, and the dashboard goes on", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(threadRetry):
		}
	}
}

var threadRetry = 5 * time.Second

// expireThread runs instead of that while Thread is off.
func (s *Server) expireThread(ctx context.Context) {
	(&thread.App{Dir: s.cfg.ThreadDir()}).Expire(ctx)
}

// threadReport is the address of one question, if the dashboard shows the very report
// that Thread read in this folder, and not another one of the same name. It reads no
// report. The address says which question it is for, and the dashboard opens only that.
func (s *Server) threadReport(folder, run string, section int, asked string) string {
	if section < 1 || asked == "" {
		return ""
	}
	// Match the name before looking up any paths on disk.
	for _, e := range s.store.Entries() {
		var file string
		switch e.Source {
		case "central":
			if filepath.Base(folder) != e.Project {
				continue
			}
			base := filepath.Join(config.Expand(s.cfg.CentralDir), e.Project)
			rel, err := filepath.Rel(base, e.Path)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			file = rel
		case "project":
			const prefix = "/.harness/"
			i := strings.LastIndex(e.Path, prefix)
			if i < 0 || filepath.Base(folder) != ".harness" {
				continue
			}
			file = e.Path[i+len(prefix):]
		default:
			continue
		}
		if thread.RunKey(file, e.Project, e.Run) != run {
			continue
		}
		path, err := threadPath(e)
		if err != nil || path != filepath.Join(folder, file) {
			continue
		}
		base := connect.ConsoleURL()
		if base == "" {
			base = s.cfg.BaseURL()
		}
		return fmt.Sprintf("%s/r/%s/%s?thread=%s#sec-%d", base, url.PathEscape(e.Project), url.PathEscape(e.Run), threadSeal(path, section, asked), section)
	}
	return ""
}

// threadPath is where a report really is, and so where its answers go. The file itself can
// still be a link to another report. Then this is the place of the link.
func threadPath(e store.Entry) (string, error) {
	dir, err := filepath.EvalSymlinks(filepath.Dir(e.Path))
	return filepath.Join(dir, filepath.Base(e.Path)), err
}

// threadSeal names one question of one report file, and says nothing itself.
func threadSeal(path string, section int, asked string) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%s", path, section, asked)))
}

// threadMeant says if a report that was just read has the question that a link from
// Thread is for. Since Thread made the link, its words can have changed, or the dashboard
// can show another report of the same name, and an answer would go there. An answer is filed
// under the id of a question, so no other one in the report may share it.
func threadMeant(rep *manifest.Report, e store.Entry, seal string) bool {
	path, err := threadPath(e)
	if err != nil || rep.ID != e.Run || rep.Project != e.Project {
		return false
	}
	ids := map[string]int{}
	for _, b := range rep.Blocks {
		ids[manifest.InteractiveID(b)]++
	}
	for n, b := range rep.Blocks {
		if manifest.InteractiveTypes[b.Type] && threadSeal(path, n+1, manifest.Asked(b)) == seal && ids[manifest.InteractiveID(b)] == 1 {
			return true
		}
	}
	return false
}

var errThreadChanged = errors.New("This is not what Thread showed you. The report changed, or Deck shows another one of the same name now. Copy what you typed, then open it again from Thread.")

const threadStyle = "body{background:#0d0e10;color:#d6d7da;font:15px/1.6 ui-monospace,Menlo,monospace;max-width:38rem;margin:15vh auto;padding:0 1.5rem}h1{font-size:1.1rem}a{color:#a9b1f5}"

// threadRefuses answers instead of a report page that a link from Thread is not for.
func threadRefuses(w http.ResponseWriter, e store.Entry) {
	style := sha256.Sum256([]byte(threadStyle))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'sha256-"+base64.StdEncoding.EncodeToString(style[:])+"'")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusConflict)
	fmt.Fprintf(w, `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>The report changed</title><style>%s</style>
<h1>This is not what Thread showed you</h1><p>The report changed, or Deck shows another one of the same name now.</p>
<p>Press Check now in Thread to see what it asks now, or <a href="/r/%s/%s">open the report</a>.</p></html>
`, threadStyle, url.PathEscape(e.Project), url.PathEscape(e.Run))
}
