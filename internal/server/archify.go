package server

import (
	"crypto/sha256"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/archify"
	"github.com/TaylorFinklea/harness-deck/internal/archview"
	"github.com/TaylorFinklea/harness-deck/internal/config"
)

// Keep discovery and artifact hashing off the dashboard watcher. The ordinary
// report scan publishes changes through SSE after the importer commits them.
func (s *Server) collectArchify() {
	var collector archify.Collector
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var last string
	for {
		errs := collector.Collect(config.Expand(s.cfg.CentralDir), s.enabledRoots())
		if len(errs) == 0 {
			last = ""
		} else if msg := errs[0].Error(); msg != last {
			log.Printf("Archify collection: %d skipped, first error: %s", len(errs), msg)
			last = msg
		}
		<-ticker.C
	}
}

func archifyURL(project, run string) string {
	return "/r/" + url.PathEscape(project) + "/" + url.PathEscape(run) + "/archify?embed=1"
}

func (s *Server) handleArchify(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	_, entry, err := s.store.Get(r.PathValue("project"), r.PathValue("run"))
	if err != nil || entry.ArchifyRoot == "" {
		http.NotFound(w, r)
		return
	}
	data, err := archify.ReadSnapshot(entry.Dir, "viewer.html")
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != filepath.Base(entry.Dir) {
		http.Error(w, "Saved visual failed integrity verification", http.StatusConflict)
		return
	}
	archview.Serve(w, r, data)
}
