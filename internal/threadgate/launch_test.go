package threadgate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDirectoryAndLock(t *testing.T) {
	dir := tempDir(t)
	missing := filepath.Join(dir, "missing")
	link := filepath.Join(dir, "link")
	long := filepath.Join(dir, strings.Repeat("d", 110))
	public := filepath.Join(dir, "public")
	must(t, os.Mkdir(long, 0700))
	must(t, os.Mkdir(public, 0700))
	must(t, os.Chmod(public, 0750))
	must(t, os.Symlink(dir, link))
	for _, p := range []string{missing, link, link + "/", public, long} {
		if _, err := Listen(Options{Dir: p}); err == nil {
			t.Fatal("unsafe directory accepted")
		}
		if _, err := Ask(t.Context(), p); err == nil {
			t.Fatal("unsafe directory contacted")
		}
	}
	for _, file := range []string{"thread.lock", "thread.sock"} {
		bad := tempDir(t)
		target := filepath.Join(bad, "foreign")
		must(t, os.WriteFile(target, []byte("untouched"), 0600))
		name := filepath.Join(bad, file)
		must(t, os.Symlink(target, name))
		if _, err := Listen(Options{Dir: bad}); err == nil {
			t.Fatal("symlink accepted")
		}
		if p, err := os.Readlink(name); err != nil || p != target {
			t.Fatal("symlink removed")
		}
	}
	f := start(t, dir)
	name, code := f.ask(t)
	fi, err := os.Lstat(filepath.Join(dir, "thread.sock"))
	must(t, err)
	if fi.Mode() != os.ModeSocket|0600 {
		t.Fatal("wrong socket mode")
	}
	if _, err := Listen(Options{Dir: dir}); err == nil || !strings.Contains(err.Error(), "lock") {
		t.Fatal("second Listen must fail on lock")
	}
	f.send(t, f.exchangeRequest(code), 200)
	gone(t, name)
	f.check(t, f.login(t))
}

func TestCrashRecovery(t *testing.T) {
	dir := tempDir(t)
	g, err := Listen(Options{Dir: dir})
	must(t, err)
	page, err := g.open()
	must(t, err)
	// Simulate kernel cleanup on process exit without running Serve's cleanup.
	must(t, g.tcp.Close())
	must(t, g.socket.Close())
	must(t, g.lock.Close())
	if _, err := Ask(t.Context(), dir); !errors.Is(err, ErrClosed) {
		t.Fatal("stale socket not treated as closed")
	}
	foreign := filepath.Join(dir, "open-"+randomHex(16)+".html")
	target := filepath.Join(dir, "open-other.html")
	link := filepath.Join(dir, "open-"+randomHex(16)+".html")
	must(t, os.WriteFile(foreign, []byte("another program"), 0600))
	must(t, os.WriteFile(target, []byte(marker), 0600))
	must(t, os.Symlink(target, link))
	f := start(t, dir)
	gone(t, filepath.Join(dir, page))
	f.check(t, f.login(t))
	f.stop()
	if p, err := os.Readlink(link); err != nil || p != target {
		t.Fatal("removed link")
	}
	for file, want := range map[string]string{foreign: "another program", target: marker} {
		content, err := os.ReadFile(file)
		must(t, err)
		if string(content) != want {
			t.Error("foreign file changed")
		}
	}
}

func TestAskRejectsBadReply(t *testing.T) {
	dir := tempDir(t)
	name := filepath.Join(dir, "thread.sock")
	ln, err := net.Listen("unix", name)
	must(t, err)
	defer ln.Close()
	must(t, os.Chmod(name, 0600))
	if _, err := Listen(Options{Dir: dir}); err == nil {
		t.Fatal("took a foreign socket")
	}
	probe, err := ln.Accept()
	must(t, err)
	probe.Close()
	base := "open-" + randomHex(16) + ".html"
	target := filepath.Join(dir, base)
	link := "open-" + randomHex(16) + ".html"
	must(t, os.WriteFile(target, []byte("unsafe"), 0600))
	must(t, os.Chmod(target, 0644))
	must(t, os.Symlink(target, filepath.Join(dir, link)))
	for _, reply := range []string{base, link, "../" + base, target, "./" + base, randomHex(32)} {
		done := make(chan error, 1)
		go func() {
			c, err := ln.Accept()
			if err == nil {
				c.SetDeadline(time.Now().Add(time.Second))
				_, err = io.CopyN(io.Discard, c, int64(len(request)))
				fmt.Fprintln(c, reply)
				c.Close()
			}
			done <- err
		}()
		file, err := Ask(t.Context(), dir)
		must(t, <-done)
		if err == nil || file != "" || strings.Contains(err.Error(), reply) {
			t.Fatal("unsafe reply accepted or echoed")
		}
	}
}

func TestListenerFailure(t *testing.T) {
	for _, unix := range []bool{true, false} {
		dir := tempDir(t)
		g, err := Listen(Options{Dir: dir})
		must(t, err)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- g.Serve(ctx) }()
		name, err := Ask(t.Context(), dir)
		must(t, err)
		if unix {
			g.socket.Close()
		} else {
			g.tcp.Close()
		}
		select {
		case err := <-done:
			if err == nil {
				t.Error("listener failure not reported")
			}
		case <-time.After(2 * time.Second):
			t.Error("Serve did not stop")
		}
		cancel()
		gone(t, name)
		gone(t, filepath.Join(dir, "thread.sock"))
		start(t, dir).stop()
	}
}
