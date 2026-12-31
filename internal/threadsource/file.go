package threadsource

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

const uuid = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`

var (
	threadID = regexp.MustCompile(`^` + uuid + `$`)
	rollout  = regexp.MustCompile(`^\.codex/sessions/(\d{4})/(\d{2})/(\d{2})/rollout-(\d{4})-(\d{2})-(\d{2})T\d{2}-\d{2}-\d{2}-(` + uuid + `)\.jsonl$`)
)

// locate checks the grant without opening anything. It returns the real home
// folder and the names that lead from there to the file.
func (g Grant) locate() (home string, parts []string, err error) {
	host, err := os.Hostname()
	if err != nil || host == "" || g.Host == "" || !threadID.MatchString(g.Thread) {
		return "", nil, errGrant
	}
	if g.Host != host {
		return "", nil, errHost
	}
	if home, err = os.UserHomeDir(); err != nil || !filepath.IsAbs(home) {
		return "", nil, errGrant
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return "", nil, errGrant
	}
	rel, below := strings.CutPrefix(g.Path, strings.TrimSuffix(home, "/")+"/")
	m := rollout.FindStringSubmatch(rel)
	if !below || m == nil || m[1] != m[4] || m[2] != m[5] || m[3] != m[6] || m[7] != g.Thread {
		return "", nil, errGrant
	}
	return home, strings.Split(rel, "/"), nil
}

func mine(fi os.FileInfo) (*syscall.Stat_t, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return st, ok && int(st.Uid) == os.Getuid()
}

// inode is zero if there is none, which no checkpoint has.
func inode(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ino
	}
	return 0
}

// guarded is an own folder that nobody else can write to.
func guarded(fi os.FileInfo) bool {
	_, ok := mine(fi)
	return ok && fi.IsDir() && fi.Mode().Perm()&0o022 == 0
}

// single is an own regular file with one name that nobody else can write to.
func single(fi os.FileInfo) bool {
	st, ok := mine(fi)
	return ok && fi.Mode().IsRegular() && st.Nlink == 1 && fi.Mode().Perm()&0o022 == 0
}

// realFolder wants the physical path itself, not a link to it.
func realFolder(path string) (os.FileInfo, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) || real != path {
		return nil, errCheckout
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.IsDir() {
		return nil, errCheckout
	}
	if _, ok := mine(fi); !ok {
		return nil, errCheckout
	}
	return fi, nil
}

// open goes down one name at a time. os.Root alone would follow a link that
// stays below it, so each name must be the real thing both before and after it
// is opened.
func open(home string, parts []string) (*os.File, os.FileInfo, error) {
	dir, err := os.OpenRoot(home)
	if err != nil {
		return nil, nil, errUnsafe
	}
	defer func() { dir.Close() }()
	if fi, err := dir.Stat("."); err != nil || !guarded(fi) {
		return nil, nil, errUnsafe
	}
	last := len(parts) - 1
	for _, name := range parts[:last] {
		want, err := dir.Lstat(name)
		if err != nil || !guarded(want) {
			return nil, nil, errUnsafe
		}
		next, err := dir.OpenRoot(name)
		if err != nil {
			return nil, nil, errUnsafe
		}
		dir.Close()
		dir = next
		if got, err := dir.Stat("."); err != nil || !os.SameFile(want, got) {
			return nil, nil, errUnsafe
		}
	}
	want, err := dir.Lstat(parts[last])
	if err != nil || !single(want) {
		return nil, nil, errUnsafe
	}
	f, err := dir.OpenFile(parts[last], os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, errUnsafe
	}
	got, err := f.Stat()
	if err != nil || !single(got) || !os.SameFile(want, got) {
		f.Close()
		return nil, nil, errUnsafe
	}
	return f, got, nil
}
