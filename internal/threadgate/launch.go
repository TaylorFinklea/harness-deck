package threadgate

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

// ErrClosed means no Deck answered in the requested directory.
var ErrClosed = errors.New("no Thread gate is listening")

func private(fi os.FileInfo) bool {
	return fi.Mode().Perm()&0077 == 0 && fi.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func socketPath(dir string) (string, error) {
	fi, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		return "", err
	}
	if dir == "" || !fi.IsDir() || !private(fi) {
		return "", errors.New("Thread needs a private directory owned by this user (0700)")
	}
	name := filepath.Join(dir, "thread.sock")
	if len(name) >= len(syscall.RawSockaddrUnix{}.Path) {
		return "", errors.New("Thread socket path too long")
	}
	return name, nil
}

// Listen reserves the directory until Serve returns.
func Listen(o Options) (_ *Gate, err error) {
	name, err := socketPath(o.Dir)
	if err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(o.Dir, "thread.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	g := &Gate{opts: o, lock: lock, now: time.Now}
	defer func() {
		if err != nil {
			if g.socket != nil {
				g.socket.Close()
			}
			if g.tcp != nil {
				g.tcp.Close()
			}
			lock.Close()
		}
	}()
	fi, err := lock.Stat()
	if err != nil || !fi.Mode().IsRegular() || !private(fi) {
		return nil, errors.New("invalid Thread lock")
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("cannot lock Thread directory (another Deck running?): %w", err)
	}
	if err := g.cleanup(); err != nil {
		return nil, err
	}
	g.tcp, err = net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	g.socket, err = net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(name, 0600); err != nil {
		return nil, err
	}
	fi, err = os.Lstat(name)
	if err != nil {
		return nil, err
	}
	g.socket.SetUnlinkOnClose(false)
	g.socketInfo = fi
	return g, nil
}

const marker = "<!doctype html><!-- Harness Deck Thread -->"

var pageName = regexp.MustCompile(`^open-[a-f0-9]{32}\.html$`)

func isPage(name string) bool {
	fi, err := os.Lstat(name)
	return err == nil && fi.Mode().IsRegular() && private(fi) && fi.Sys().(*syscall.Stat_t).Nlink == 1
}

// A name alone isn't proof that a file left after a crash is ours.
func removePage(name string) error {
	if !isPage(name) {
		return nil
	}
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	prefix, err := io.ReadAll(io.LimitReader(f, int64(len(marker))))
	if err != nil || string(prefix) != marker {
		return err
	}
	return os.Remove(name)
}

func (g *Gate) removeSocket() error {
	name := filepath.Join(g.opts.Dir, "thread.sock")
	fi, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || fi.Mode().Type() != os.ModeSocket || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("invalid Thread socket")
	}
	if g.socketInfo != nil {
		if !os.SameFile(fi, g.socketInfo) {
			return errors.New("Thread socket replaced")
		}
	} else {
		// At startup only a stale socket can be reclaimed.
		c, err := net.DialTimeout("unix", name, time.Second)
		if err == nil {
			c.Close()
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return errors.New("Thread socket in use")
		}
	}
	return os.Remove(name)
}

func (g *Gate) cleanup() error {
	err := g.removeSocket()
	files, readErr := os.ReadDir(g.opts.Dir)
	for _, f := range files {
		if pageName.MatchString(f.Name()) {
			err = errors.Join(err, removePage(filepath.Join(g.opts.Dir, f.Name())))
		}
	}
	return errors.Join(err, readErr)
}

func (g *Gate) open() (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.expire(now)
	if len(g.codes) >= 8 {
		return "", errors.New("too many pending opens")
	}
	c := &code{
		value:   randomHex(32),
		expires: now.Add(time.Minute),
		file:    filepath.Join(g.opts.Dir, "open-"+randomHex(16)+".html"),
	}
	script := `location.replace("` + g.Origin() + `/#code=` + c.value + `")`
	hash := sha256.Sum256([]byte(script))
	csp := "default-src 'none'; base-uri 'none'; form-action 'none'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(hash[:]) + "'"
	f, err := os.OpenFile(c.file, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = fmt.Fprintf(f, `%s
<meta http-equiv="Content-Security-Policy" content="%s">
<meta name="referrer" content="no-referrer">
<script>%s</script>`, marker, csp, script)
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(c.file)
		return "", err
	}
	g.codes = append(g.codes, c)
	return filepath.Base(c.file), nil
}

const request = "open\n"

func (g *Gate) serveOpen(ctx context.Context) error {
	for {
		conn, err := g.socket.Accept()
		if err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		var b [len(request)]byte
		if _, err := io.ReadFull(conn, b[:]); err == nil && string(b[:]) == request {
			name, _ := g.open()
			fmt.Fprintln(conn, name)
		}
		stop()
		conn.Close()
	}
}

// Ask returns a private file path. Only the basename crosses the socket.
func Ask(ctx context.Context, dir string) (string, error) {
	name, err := socketPath(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrClosed
	}
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrClosed
	}
	if err != nil || fi.Mode().Type() != os.ModeSocket || !private(fi) {
		return "", errors.New("invalid Thread socket")
	}
	conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", name)
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, os.ErrNotExist) {
		return "", ErrClosed
	}
	if err != nil {
		return "", err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		return "", err
	}
	reply, err := io.ReadAll(io.LimitReader(conn, 128))
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || len(reply) == 0 {
		return "", ErrClosed
	}
	base := string(reply[:len(reply)-1])
	if reply[len(reply)-1] != '\n' || !pageName.MatchString(base) || !isPage(filepath.Join(dir, base)) {
		return "", errors.New("Thread could not open a private page")
	}
	return filepath.Join(dir, base), nil
}
