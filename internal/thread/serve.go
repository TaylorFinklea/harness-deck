package thread

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/threadgate"
)

//go:embed page/thread.html page/thread.css page/thread.js
var pageFiles embed.FS

const (
	checkLimit = 2 * time.Minute // for one check
	lookEvery  = 2 * time.Second // for what another tab or the command changed
	tidyEvery  = time.Hour
)

// Serve opens Thread on its own port of this Mac, until the context ends. The page
// is behind the gate, which only the owner's account can open.
func Serve(ctx context.Context, a *App) error {
	if err := os.MkdirAll(filepath.Dir(a.Dir), 0o700); err != nil {
		return errors.New("the folder above the private folder could not be created")
	}
	if err := a.Prepare(); err != nil {
		return err
	}
	page, err := shell()
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	gate, err := threadgate.Listen(threadgate.Options{Dir: a.Dir, Page: page, API: a.api(ctx)})
	if err != nil {
		return err
	}
	go a.watch(ctx, gate.Changed)
	return gate.Serve(ctx)
}

// Expire removes what has been kept long enough while Thread is off. It opens nothing,
// and makes no folder where there is none.
func (a *App) Expire(ctx context.Context) {
	tidy := time.NewTicker(tidyEvery)
	defer tidy.Stop()
	for {
		a.clean()
		select {
		case <-ctx.Done():
			return
		case <-tidy.C:
		}
	}
}

func (a *App) clean() {
	if err := a.Tidy(); err != nil && !errors.Is(err, errBusy) && !errors.Is(err, errNone) {
		log.Printf("harness-deck: thread: %v", err)
	}
}

// watch tells the open pages about a new state, whoever saved it, and removes what
// has been kept long enough even if nobody looks.
func (a *App) watch(ctx context.Context, changed func()) {
	look, tidy := time.NewTicker(lookEvery), time.NewTicker(tidyEvery)
	defer look.Stop()
	defer tidy.Stop()
	a.clean()
	path := filepath.Join(a.Dir, StateName)
	last, _ := os.Lstat(path)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tidy.C:
			a.clean()
		case <-look.C:
			// Every save makes a new file.
			now, _ := os.Lstat(path)
			if (now == nil) != (last == nil) || now != nil && !os.SameFile(now, last) {
				changed()
			}
			last = now
		}
	}
}

// ---- the page ----

// shell is the page without anything private in it. Its policy allows exactly the one
// script and the one style that are part of it, and no markup made from text.
func shell() (http.Handler, error) {
	part := func(name string) string {
		data, err := pageFiles.ReadFile("page/" + name)
		if err != nil {
			panic(err)
		}
		return string(data)
	}
	html, css, js := part("thread.html"), part("thread.css"), part("thread.js")
	if strings.Contains(strings.ToLower(js), "</script") || strings.Contains(strings.ToLower(css), "</style") {
		return nil, errors.New("the page of this build is broken")
	}
	sum := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return "'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'"
	}
	policy := "default-src 'none'; script-src " + sum(js) + "; style-src " + sum(css) + "; img-src data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'; trusted-types 'none'"
	page := []byte(strings.NewReplacer("{{style}}", "<style>"+css+"</style>", "{{script}}", "<script>"+js+"</script>").Replace(html))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	}), nil
}

// ---- what the page asks for ----

// api answers the open page. The gate has already checked who is asking. The context
// is that of the server: a check goes on if its page is closed.
func (a *App) api(ctx context.Context) http.Handler {
	mux := http.NewServeMux()
	handle := func(path string, h func(body []byte) (any, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			var out any
			if err == nil {
				out, err = h(body)
			}
			status := http.StatusOK
			if err != nil {
				var no refusal
				switch {
				case errors.Is(err, ErrStale):
					status = http.StatusConflict
				case errors.As(err, &no):
					status = http.StatusBadRequest
				default:
					status = http.StatusInternalServerError
				}
				text := err.Error()
				if status == http.StatusInternalServerError && !known(err) {
					log.Printf("harness-deck: thread: %v", err)
					text = "Thread could not do that. The log of Harness Deck says why"
				}
				out = map[string]string{"error": text}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(out)
		})
	}
	type said struct {
		ID   string `json:"id"` // of the act
		View View   `json:"view"`
	}
	handle("/api/view", func([]byte) (any, error) { return a.View() })
	handle("/api/check", func([]byte) (any, error) {
		run, stop := context.WithTimeout(ctx, checkLimit)
		defer stop()
		if err := a.Refresh(run); err != nil {
			return nil, err
		}
		return a.View()
	})
	handle("/api/act", func(body []byte) (any, error) {
		var s Say
		if err := strict(body, &s); err != nil {
			return nil, err
		}
		if _, err := a.Say(s); err != nil {
			return nil, err
		}
		v, err := a.View()
		return said{(&Act{Key: s.Key}).id(), v}, err
	})
	handle("/api/undo", func(body []byte) (any, error) {
		var s struct {
			ID  string `json:"id"`
			Key string `json:"key"`
		}
		if err := strict(body, &s); err != nil {
			return nil, err
		}
		if err := a.Undo(s.ID, s.Key); err != nil {
			return nil, err
		}
		v, err := a.View()
		return said{s.ID, v}, err
	})
	return mux
}

func strict(body []byte, into any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if dec.Decode(into) != nil || dec.Decode(new(any)) != io.EOF {
		return refusal("the page asked for something that Thread does not know")
	}
	return nil
}

// known is true for an error that is written for the owner, and names nothing private.
func known(err error) bool {
	return errors.Is(err, errState) || errors.Is(err, errBusy) || errors.Is(err, errNone) || errors.Is(err, errFull)
}
