// Package threadgate serves Thread on its own loopback port. Only the owner's
// account can ask for an opening page. This does not protect against a program
// already running under that account. The page must lock when its live stream
// ends, before trusting the port again.
package threadgate

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"
)

type Options struct {
	Dir  string       // Existing private directory owned by the current user.
	Page http.Handler // Public shell. Must contain no private data.
	API  http.Handler // Authenticated POST requests.
}

type Gate struct {
	opts       Options
	lock       *os.File
	tcp        net.Listener
	socket     *net.UnixListener
	socketInfo os.FileInfo
	now        func() time.Time
	streams    sync.Map // one buffered channel per connection

	mu    sync.Mutex
	codes []*code
	tabs  []*tab
}

type code struct {
	value, file string
	expires     time.Time
}

type tab struct {
	token string
	last  time.Time
	live  int
}

func (g *Gate) Origin() string { return "http://" + g.tcp.Addr().String() }

// Serve owns both listeners. Losing either closes the other and every tab.
func (g *Gate) Serve(ctx context.Context) error {
	run, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	s := http.Server{
		Handler:                      http.HandlerFunc(g.handle),
		BaseContext:                  func(net.Listener) context.Context { return run },
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            5 * time.Second,
		ReadTimeout:                  15 * time.Second,
		IdleTimeout:                  time.Minute,
		// A handler panic might contain private request data.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	var workers sync.WaitGroup
	workers.Go(func() { stop(s.Serve(g.tcp)) })
	workers.Go(func() { stop(g.serveOpen(run)) })
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for run.Err() == nil {
		select {
		case <-run.Done():
		case <-tick.C:
			g.mu.Lock()
			g.expire(g.now())
			g.mu.Unlock()
		}
	}
	var err error
	if ctx.Err() == nil {
		err = context.Cause(run)
	}
	// Shutdown would wait for blocked writes. Close breaks them immediately.
	s.Close()
	g.socket.Close()
	workers.Wait()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tabs, g.codes = nil, nil
	defer g.lock.Close()
	return errors.Join(err, g.cleanup())
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Called with mu held. An open stream keeps a tab alive even between pings.
func (g *Gate) expire(now time.Time) {
	g.codes = slices.DeleteFunc(g.codes, func(c *code) bool {
		if now.Before(c.expires) {
			return false
		}
		removePage(c.file)
		return true
	})
	g.tabs = slices.DeleteFunc(g.tabs, func(t *tab) bool {
		return t.live == 0 && now.Sub(t.last) >= 24*time.Hour
	})
}

func (g *Gate) exchange(value string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.expire(now)
	found := -1
	for i, c := range g.codes {
		if subtle.ConstantTimeCompare([]byte(c.value), []byte(value)) == 1 {
			found = i
		}
	}
	if found < 0 {
		return ""
	}
	// If there are too many, the one that was closed for longest makes room.
	if len(g.tabs) >= 32 {
		oldest := -1
		for i, t := range g.tabs {
			if t.live == 0 && (oldest < 0 || t.last.Before(g.tabs[oldest].last)) {
				oldest = i
			}
		}
		if oldest < 0 {
			return ""
		}
		g.tabs = slices.Delete(g.tabs, oldest, oldest+1)
	}
	removePage(g.codes[found].file)
	g.codes = slices.Delete(g.codes, found, found+1)
	t := &tab{token: randomHex(32), last: now}
	g.tabs = append(g.tabs, t)
	return t.token
}

func (g *Gate) authorize(token string, live bool) *tab {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.expire(now)
	var match *tab
	for _, t := range g.tabs {
		if subtle.ConstantTimeCompare([]byte(t.token), []byte(token)) == 1 {
			match = t
		}
	}
	if match != nil {
		match.last = now
		if live {
			match.live++
		}
	}
	return match
}
