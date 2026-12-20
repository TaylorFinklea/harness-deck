package archify

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

const (
	maxHTML    = 32 << 20
	maxReceipt = 4 << 20
	maxEntries = 50000
	maxDepth   = 32
)

// Open the resolved path one directory at a time. Reject symlink replacements
// even in an ancestor, and verify each opened inode before descending.
func openCanonical(path string) (*os.Root, error) {
	root, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" {
			continue
		}
		next, err := openChild(root, part)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}

func plain(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return info.Mode().IsRegular() && ok && st.Nlink == 1
}

func same(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// Check both the directory entry and the opened descriptor. A FIFO swapped
// in between the two checks cannot block the collector.
func read(root *os.Root, name string, info os.FileInfo, limit int64) ([]byte, error) {
	if !plain(info) || info.Size() > limit {
		return nil, fmt.Errorf("unsafe or oversized file %q", name)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !same(info, current) || !plain(current) {
		return nil, fmt.Errorf("file changed while opening %q", name)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != info.Size() {
		return nil, fmt.Errorf("file changed while reading %q", name)
	}
	return data, nil
}

// Collector remembers file identities and verified metadata, never HTML.
// Its zero value is ready to use. Each scan drops disappeared or disabled paths.
type Collector struct {
	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	info     os.FileInfo
	d        delivery
	finished string
	err      error
}

type scan struct {
	board         *boardLink
	root          *os.Root
	project, dest string
	old, next     map[string]cached
	finals        map[delivery]string
	viewers       []string
	errs          []error
	entries       int
}

func newScan(root *os.Root, dest, project string) *scan {
	return &scan{root: root, project: filepath.Base(project), dest: dest, finals: make(map[delivery]string)}
}

func (s *scan) key(name string) string {
	return s.dest + "\x00" + filepath.Join(s.root.Name(), name)
}

func (s *scan) receipt(name string, full bool) (cached, error) {
	info, err := s.root.Lstat(name)
	if err != nil {
		return cached{}, err
	}
	key := s.key(name)
	c := s.old[key]
	if !plain(info) || !same(c.info, info) {
		data, err := read(s.root, name, info, maxReceipt)
		if err != nil {
			return cached{}, err
		}
		c = cached{info: info}
		if full {
			var f finalize
			if c.err = json.Unmarshal(data, &f); c.err == nil {
				c.d, c.err = f.verify()
				c.finished = f.FinishedAt
			}
		} else if c.err = json.Unmarshal(data, &c.d); c.err == nil && !c.d.valid() {
			c.err = errors.New("expected a current Archify v1 delivery")
		}
		if c.err != nil {
			// Never retain arbitrary-sized fields from malformed receipts.
			c.d, c.finished = delivery{}, ""
		}
	}
	if s.next != nil {
		s.next[key] = c
	}
	return c, c.err
}

// Index full receipts by content and delivery ID. --out-dir may leave many
// earlier reviews under the same tree, even with identical file names.
func (s *scan) walk(dir string, depth int, explicit bool) {
	if depth > maxDepth || s.entries >= maxEntries {
		s.errs = append(s.errs, errors.New("Archify scan limit exceeded"))
		return
	}
	f, err := s.root.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK, 0)
	if err != nil {
		s.errs = append(s.errs, err)
		return
	}
	defer f.Close()
	for {
		entries, err := f.ReadDir(128)
		if err == io.EOF {
			return
		}
		if err != nil {
			s.errs = append(s.errs, err)
			return
		}
		for _, e := range entries {
			s.entries++
			name := filepath.Join(dir, e.Name())
			switch {
			case e.IsDir():
				s.walk(name, depth+1, explicit)
			case strings.HasSuffix(name, ".finalize.json"):
				c, err := s.receipt(name, true)
				if err == nil {
					s.finals[c.d] = c.finished
				} else if c.info == nil {
					s.errs = append(s.errs, err)
				}
			case !explicit && strings.HasSuffix(name, ".html"):
				s.viewers = append(s.viewers, name)
			}
			if s.entries >= maxEntries {
				if depth == 0 {
					s.errs = append(s.errs, errors.New("Archify scan limit exceeded"))
				}
				return
			}
		}
	}
}

func (s *scan) ready(stem string) error {
	for _, path := range []string{stem + ".delivery-pending.json", stem + ".delivery-lock.json", filepath.Join(filepath.Dir(stem), ".archify-delivery-lock.json")} {
		if _, err := s.root.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			return errors.New("Archify delivery is pending or locked")
		}
	}
	return nil
}

func (s *scan) importHTML(name string, explicit bool) (string, error) {
	stem := strings.TrimSuffix(name, ".html")
	sidecar := stem + ".delivery.json"
	current, err := s.receipt(sidecar, false)
	if err != nil {
		if !explicit && errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	d := current.d
	if explicit {
		// The usual case needs no traversal of the user's other files.
		if c, err := s.receipt(stem+".finalize.json", true); err == nil && c.d == d {
			s.finals[d] = c.finished
		} else {
			s.walk(".", 0, true)
		}
	}
	created, ok := s.finals[d]
	if !ok {
		if !explicit { // Unfinished, failed or superseded attempt.
			return "", nil
		}
		return "", errors.Join(append([]error{errors.New("no passing full finalize matching the current delivery")}, s.errs...)...)
	}
	info, err := s.root.Lstat(name)
	if err != nil {
		return "", err
	}
	key := s.key(name)
	if c := s.old[key]; plain(info) && same(c.info, info) && c.d == d {
		s.next[key] = c
		return "", c.err
	}
	if err := s.ready(stem); err != nil {
		return "", err
	}
	viewer, err := read(s.root, name, info, maxHTML)
	if err != nil {
		return "", err
	}
	manifest, err := report(s.project, d, created, viewer)
	if err == nil {
		// Delivery can be replaced while reading a large viewer.
		if now, err := s.root.Lstat(sidecar); err != nil || !same(now, current.info) {
			return "", errors.New("delivery changed during import")
		}
		if err := s.ready(stem); err != nil {
			return "", err
		}
		if err := publish(s.dest, d.Artifact.SHA256, manifest, viewer, explicit, s.board); err != nil {
			return "", err // retry transient storage failures on the next scan
		}
	}
	if s.next != nil {
		s.next[key] = cached{info: info, d: d, err: err}
	}
	if err != nil {
		return "", err
	}
	return "archify-" + d.Artifact.SHA256, nil
}

// Import explicitly imports an HTML file, including one outside the project.
// A successful explicit import restores a previously deleted digest.
func Import(central, projectRoot, htmlPath string) (string, error) {
	return ImportInto(ProjectDir(central, projectRoot), projectRoot, htmlPath)
}

// ImportInto uses the exact destination validated by the CLI before opening
// the input. A change to a project alias cannot redirect publication.
func ImportInto(dest, projectRoot, htmlPath string) (string, error) {
	if !strings.HasSuffix(htmlPath, ".html") {
		return "", errors.New("expected an Archify .html file")
	}
	root, err := os.OpenRoot(filepath.Dir(htmlPath) + "/.")
	if err != nil {
		return "", err
	}
	defer root.Close()
	return newScan(root, dest, projectRoot).importHTML(filepath.Base(htmlPath), true)
}

// Collect scans only the supplied enabled projects. Missing .archify trees and
// incomplete pairs are normal. One bad file does not prevent other imports.
func (c *Collector) Collect(central string, roots []string) []error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := make(map[string]cached)
	var errs []error
	for _, project := range roots {
		// Resolve once and derive both the open source and its history key from
		// that identity. The alias isn't consulted again while importing.
		abs, err := filepath.Abs(project)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		canonical, err := filepath.EvalSymlinks(abs)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		source := filepath.Join(canonical, ".archify")
		parent, err := openCanonical(canonical)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		root, err := openChild(parent, ".archify")
		parent.Close()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		s := newScan(root, canonicalDir(central, canonical), project)
		s.old, s.next = c.cache, next
		s.walk(".", 0, false)
		for _, name := range s.viewers {
			if _, err := s.importHTML(name, false); err != nil {
				s.errs = append(s.errs, fmt.Errorf("%s: %w", name, err))
			}
		}
		for _, err := range s.errs {
			errs = append(errs, fmt.Errorf("%s: %w", source, err))
		}
		root.Close()
	}
	c.cache = next
	return errs
}
