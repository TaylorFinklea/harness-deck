package thread

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Files of the private folder. Nothing else in it is read, changed or removed,
// so the files of the listener can live beside them.
const (
	StateName = "state.json"
	markName  = ".harness-deck-thread" // says that the folder is ours
	lockName  = ".lock"                // held for a moment, around each change
	busyName  = ".check"               // held for a whole check
)

const (
	maxState = 4 << 20
	lockWait = 10 * time.Second
)

// folder is the owner's private folder, pinned while it is open.
type folder struct {
	path string
	dir  *os.Root
}

// openFolder opens a folder this made earlier. With make it also creates one, or
// takes over an empty private one. Any other folder is refused.
func openFolder(path string, make bool) (_ *folder, err error) {
	if path, err = physical(path); err != nil {
		return nil, err
	}
	if make {
		if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, errors.New("the private folder could not be created")
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, errNone
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !info.IsDir() || info.Mode().Perm()&0o077 != 0 || !ok || int(st.Uid) != os.Getuid() {
		return nil, errors.New("the private folder must be a real folder that only you can open (mode 700)")
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	f := &folder{path, dir}
	defer func() {
		if err != nil {
			dir.Close()
		}
	}()
	if got, err := dir.Stat("."); err != nil || !os.SameFile(info, got) {
		return nil, errors.New("the private folder changed while it was opened")
	}
	if private(dir, markName) {
		return f, nil
	}
	if !make {
		return nil, errNone
	}
	// A first start that was stopped leaves at most its own unfinished marker.
	list, err := fs.ReadDir(dir.FS(), ".")
	list = slices.DeleteFunc(list, func(e fs.DirEntry) bool {
		ours, _ := filepath.Match("."+strings.TrimPrefix(markName, ".")+".*.new", e.Name())
		return ours && private(dir, e.Name())
	})
	if err != nil || len(list) > 0 {
		return nil, errors.New("Thread's folder holds other files. Name a new or empty one as thread.dir")
	}
	return f, stage(dir, markName, []byte(Schema+"\n"))
}

// physical resolves the links above the private folder. The folder itself may not
// be one, and openFolder checks that. Folders above it may still have to be made.
func physical(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("name the private folder")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rest := filepath.Base(path)
	for above := filepath.Dir(path); ; above = filepath.Dir(above) {
		real, err := filepath.EvalSymlinks(above)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		// Folders that do not exist yet hold no links. A link that leads nowhere does.
		if _, there := os.Lstat(above); !os.IsNotExist(there) || above == filepath.Dir(above) {
			return "", errors.New("the folder above the private folder could not be opened")
		}
		rest = filepath.Join(filepath.Base(above), rest)
	}
}

func (f *folder) close() { f.dir.Close() }

// private is a plain file with one name that only the owner can open.
func private(dir *os.Root, name string) bool {
	info, err := dir.Lstat(name)
	return err == nil && privateInfo(info)
}

func privateInfo(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && info.Mode().Perm()&0o077 == 0 && st.Nlink == 1 && int(st.Uid) == os.Getuid()
}

// lock takes one of the two locks. The system drops it if the process dies.
func (f *folder) lock(name string, wait time.Duration) (func(), error) {
	file, err := f.dir.OpenFile(name, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, errors.New("the lock of the private folder could not be opened")
	}
	for end := time.Now().Add(wait); ; time.Sleep(20 * time.Millisecond) {
		if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil || !time.Now().Before(end) {
			break
		}
	}
	if err != nil {
		file.Close()
		return nil, errBusy
	}
	// Someone may have removed everything while this waited.
	held, err := file.Stat()
	now, gone := f.dir.Lstat(name)
	if err != nil || gone != nil || !os.SameFile(held, now) || !privateInfo(now) {
		file.Close()
		return nil, errors.New("the private folder changed, try again")
	}
	return func() { file.Close() }, nil
}

var (
	errBusy = errors.New("Thread is busy, try again in a moment")
	// errNone means that nothing was ever enrolled here.
	errNone = errors.New("no project is enrolled yet. Add one with hdeck thread add")
)

// readPrivate reads one whole private file, or nothing.
func readPrivate(dir *os.Root, name string, limit int64) ([]byte, error) {
	want, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !privateInfo(want) {
		return nil, errors.New("not a plain file that only you can open")
	}
	file, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if got, err := file.Stat(); err != nil || !os.SameFile(want, got) || got.Size() > limit {
		return nil, errors.New("it changed or is too large")
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = errors.New("it is too large")
	}
	return data, err
}

// stage writes the data beside its target, settles it on disk and renames it
// into place. A stop at any point leaves the old file or the new one, whole.
func stage(dir *os.Root, name string, data []byte) error {
	staged := "." + strings.TrimPrefix(name, ".") + "." + rand.Text() + ".new"
	file, err := dir.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("%s could not be written", name)
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err == nil {
		err = dir.Rename(staged, name)
	}
	if err != nil {
		dir.Remove(staged) // ours: O_EXCL created it above
		return fmt.Errorf("%s could not be written", name)
	}
	return settle(dir)
}

func settle(dir *os.Root) error {
	d, err := dir.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// sweep removes copies that a stopped run left half way. Call it with the lock
// held, because every copy is made under it.
func (f *folder) sweep() {
	list, _ := fs.Glob(f.dir.FS(), "."+StateName+".*.new")
	marks, _ := fs.Glob(f.dir.FS(), "."+strings.TrimPrefix(markName, ".")+".*.new")
	for _, staged := range append(list, marks...) {
		if private(f.dir, staged) {
			f.dir.Remove(staged)
		}
	}
}
