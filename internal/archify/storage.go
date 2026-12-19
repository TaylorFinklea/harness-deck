package archify

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ProjectDir returns the managed directory for one project. Equal basenames
// are distinct, but a project reached through an alias shares its history.
func ProjectDir(central, projectRoot string) string {
	if abs, err := filepath.Abs(projectRoot); err == nil {
		projectRoot = abs
	}
	if resolved, err := filepath.EvalSymlinks(projectRoot); err == nil {
		projectRoot = resolved
	}
	return canonicalDir(central, projectRoot)
}

func canonicalDir(central, canonical string) string {
	return filepath.Join(filepath.Clean(central)+".archify", digestOf([]byte(canonical)))
}

// Pin each managed directory before descending. A symlink must not redirect
// a write or deletion, even to another project's directory in the same tree.
func child(parent *os.Root, name string) (*os.Root, error) {
	if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	return openChild(parent, name)
}
func openChild(parent *os.Root, name string) (*os.Root, error) {
	fi, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("unsafe Archify directory %q", name)
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(fi, opened) {
		root.Close()
		return nil, errors.New("Archify directory changed during open")
	}
	return root, nil
}

// Lock the project directory itself across both CLI and dashboard processes.
// No removable lock file can strand a waiter on an obsolete inode.
func withProject(dir string, fn func(*os.Root) error) error {
	base := filepath.Dir(dir)
	if err := os.MkdirAll(filepath.Dir(base), 0700); err != nil {
		return err
	}
	parent, err := os.OpenRoot(filepath.Dir(base))
	if err != nil {
		return err
	}
	defer parent.Close()
	tree, err := child(parent, filepath.Base(base))
	if err != nil {
		return err
	}
	defer tree.Close()
	root, err := child(tree, filepath.Base(dir))
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := root.Open(".")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return fn(root)
}

// Delete suppresses this digest even if a collector is already validating it.
// An explicit Import can restore it. The source files are never touched.
func Delete(central, projectRoot, digest string) error {
	return DeleteIndexed(ProjectDir(central, projectRoot), digest)
}

// DeleteIndexed uses the pinned project key from discovery. Never resolve a
// mutable source alias again to choose the destination of a delete.
func DeleteIndexed(dir, digest string) error {
	if !digestPattern.MatchString(digest) {
		return errors.New("invalid Archify digest")
	}
	return withProject(dir, func(root *os.Root) error {
		fi, err := root.Lstat(digest)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && !fi.IsDir() {
			return errors.New("unsafe Archify run directory")
		}
		file, err := root.OpenFile(digest+".deleted", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			if err := file.Close(); err != nil {
				return err
			}
		} else {
			if !errors.Is(err, os.ErrExist) {
				return err
			}
			if marker, err := root.Lstat(digest + ".deleted"); err != nil || !plain(marker) {
				return errors.New("unsafe Archify deletion marker")
			}
		}
		return root.RemoveAll(digest)
	})
}

func publish(dir, digest string, manifest, viewer []byte, explicit bool, board *boardLink) error {
	return withProject(dir, func(root *os.Root) error {
		marker := digest + ".deleted"
		fi, err := root.Lstat(marker)
		suppressed := err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if suppressed {
			if board != nil {
				return errors.New("roadmap snapshot was deleted")
			}
			if !explicit {
				return nil
			}
			if !plain(fi) {
				return errors.New("unsafe Archify deletion marker")
			}
		}
		fi, err = root.Lstat(digest)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if board != nil {
				manifest, err = board.link(manifest, digest)
				if err != nil {
					return err
				}
			}
			tmp := ".import-" + rand.Text()
			if err := root.Mkdir(tmp, 0700); err != nil {
				return err
			}
			defer root.RemoveAll(tmp)
			if err := root.WriteFile(filepath.Join(tmp, "viewer.html"), viewer, 0600); err != nil {
				return err
			}
			if err := root.WriteFile(filepath.Join(tmp, "report.json"), manifest, 0600); err != nil {
				return err
			}
			if err := root.Rename(tmp, digest); err != nil {
				return err
			}
		case err != nil:
			return err
		case !fi.IsDir():
			return errors.New("unsafe Archify run directory")
		default:
			for _, name := range []string{"viewer.html", "report.json"} {
				info, err := root.Lstat(filepath.Join(digest, name))
				if err != nil || !plain(info) {
					return errors.New("incomplete or unsafe Archify run")
				}
			}
			if board != nil {
				run, err := openRun(root, digest)
				if err != nil {
					return err
				}
				defer run.Close()
				stored, err := readRunFile(run, "viewer.html")
				if err != nil || digestOf(stored) != digest {
					return errors.New("stored viewer integrity check failed")
				}
				raw, err := readRunFile(run, "report.json")
				if err != nil {
					return err
				}
				linked, err := board.link(raw, digest)
				if err != nil || linked == nil {
					return err
				}
				return replaceManifest(run, linked)
			}
		}
		if suppressed {
			return root.Remove(marker)
		}
		return nil
	})
}

// OpenProject opens an existing managed tree without creating directories or
// following links at the store and project boundaries.
func OpenProject(dir string) (*os.Root, error) {
	base := filepath.Dir(dir)
	parent, err := os.OpenRoot(filepath.Dir(base))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	tree, err := openChild(parent, filepath.Base(base))
	if err != nil {
		return nil, err
	}
	defer tree.Close()
	return openChild(tree, filepath.Base(dir))
}

func openRun(project *os.Root, digest string) (*os.Root, error) {
	if !digestPattern.MatchString(digest) {
		return nil, errors.New("invalid Archify digest")
	}
	if _, err := project.Lstat(digest + ".deleted"); !errors.Is(err, os.ErrNotExist) {
		return nil, os.ErrNotExist
	}
	return openChild(project, digest)
}

// ReadSnapshot opens only the two files owned by the importer.
func ReadSnapshot(dir, name string) ([]byte, error) {
	project, err := OpenProject(filepath.Dir(dir))
	if err != nil {
		return nil, err
	}
	defer project.Close()
	run, err := openRun(project, filepath.Base(dir))
	if err != nil {
		return nil, err
	}
	defer run.Close()
	return readRunFile(run, name)
}

func readRunFile(run *os.Root, name string) ([]byte, error) {
	var limit int64
	switch name {
	case "report.json":
		limit = 1 << 20
	case "viewer.html":
		limit = maxHTML
	default:
		return nil, os.ErrInvalid
	}
	fi, err := run.Lstat(name)
	if err != nil {
		return nil, err
	}
	return read(run, name, fi, limit)
}

// VerifiedViewer reads only the managed copy and verifies the digest in its path.
func VerifiedViewer(dir string) ([]byte, error) {
	data, err := ReadSnapshot(dir, "viewer.html")
	if err != nil || digestOf(data) != filepath.Base(dir) {
		return nil, errors.New("saved visual failed integrity verification")
	}
	return data, nil
}

// ManifestInfo checks the run directory even when its metadata is cached.
func ManifestInfo(project *os.Root, digest string) (os.FileInfo, error) {
	run, err := openRun(project, digest)
	if err != nil {
		return nil, err
	}
	defer run.Close()
	fi, err := run.Lstat("report.json")
	if err != nil {
		return nil, err
	}
	if !plain(fi) || fi.Size() > 1<<20 {
		return nil, os.ErrInvalid
	}
	return fi, nil
}

// SetArchived changes only display metadata, using the same lock as deletion.
func SetArchived(dir string, archived bool) error {
	return withProject(filepath.Dir(dir), func(project *os.Root) error {
		run, err := openRun(project, filepath.Base(dir))
		if err != nil {
			return err
		}
		defer run.Close()
		info, err := run.Lstat("report.json")
		if err != nil {
			return err
		}
		raw, err := read(run, "report.json", info, 1<<20)
		if err != nil {
			return err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			return errors.New("invalid Archify report")
		}
		if archived {
			fields["archived"] = json.RawMessage("true")
		} else {
			delete(fields, "archived")
		}
		raw, err = json.MarshalIndent(fields, "", "  ")
		if err != nil {
			return err
		}
		return replaceManifest(run, raw)
	})
}

func replaceManifest(run *os.Root, raw []byte) error {
	tmp := ".archive-" + rand.Text()
	if err := run.WriteFile(tmp, raw, 0600); err != nil {
		return err
	}
	defer run.Remove(tmp)
	return run.Rename(tmp, "report.json")
}
