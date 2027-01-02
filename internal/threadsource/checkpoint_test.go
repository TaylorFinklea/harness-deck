package threadsource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

// grow appends what is new to the file, as Codex does.
func (w *world) grow() {
	w.t.Helper()
	old, err := os.ReadFile(w.grant.Path)
	if err != nil || !bytes.HasPrefix(w.log.Bytes(), old) {
		w.t.Fatalf("the file on disk is not a start of the log: %v", err)
	}
	f, err := os.OpenFile(w.grant.Path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	_, err = f.Write(w.log.Bytes()[len(old):])
	if err := errors.Join(err, f.Close()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) from(c Checkpoint) (Result, error) {
	return Read(context.Background(), w.grant, c, since, until)
}

// asked is a conversation with a request that was corrected later. It returns the
// length of the log before the correction.
func asked(t *testing.T) (w *world, before int) {
	w = newWorld(t).start()
	w.turn(at(0), "t")
	w.item(at(1), "t", lead("a", "Can you unlock the CANARY phone?", "final_answer"))
	before = w.log.Len()
	w.item(at(2), "t", lead("b", "The CANARY phone is no longer needed.", "final_answer"))
	return w, before
}

func TestACheckpointFollowsAnAppendedConversation(t *testing.T) {
	w, _ := asked(t)
	first := w.read()
	if first.Next.Size != int64(w.log.Len()) || first.Next.Inode == 0 || len(first.Next.Sum) != 64 {
		t.Fatalf("%+v", first.Next)
	}
	data, _ := json.Marshal(first.Next)
	if strings.Contains(string(data), "CANARY") || strings.Contains(string(data), thread) {
		t.Errorf("a checkpoint holds no text: %s", data)
	}
	same, err := w.from(first.Next)
	if err != nil || same.Next != first.Next || !reflect.DeepEqual(same.Items, first.Items) {
		t.Fatalf("an unchanged file: %+v, %v", same, err)
	}
	w.item(at(3), "t", owner("c", "Thanks."))
	w.grow()
	more, err := w.from(first.Next)
	if err != nil || len(more.Items) != 3 || more.Next.Size <= first.Next.Size || more.Next.Inode != first.Next.Inode {
		t.Fatalf("an appended file: %+v, %v", more, err)
	}

	// Half a record is not part of it, so it can still be completed.
	line := w.log.Len()
	w.item(at(4), "t", owner("d", "One more."))
	full := bytes.Clone(w.log.Bytes())
	w.log.Truncate(line + 20)
	w.grow()
	half, err := w.from(more.Next)
	if err != nil || half.Next != more.Next || half.Reason != gapTail {
		t.Fatalf("a half record: %+v, %v", half, err)
	}
	w.log.Reset()
	w.log.Write(full)
	w.grow()
	if done, err := w.from(half.Next); err != nil || len(done.Items) != 4 || done.Partial {
		t.Fatalf("the completed record: %+v, %v", done, err)
	}
}

func TestLostHistoryIsNeverReturned(t *testing.T) {
	rename := func(w *world, data []byte) error {
		return errors.Join(os.WriteFile(w.grant.Path+".new", data, 0o600), os.Rename(w.grant.Path+".new", w.grant.Path))
	}
	for name, change := range map[string]func(w *world, before int) error{
		"cut to an earlier end":      func(w *world, n int) error { return os.Truncate(w.grant.Path, int64(n)) },
		"replaced by an earlier end": func(w *world, n int) error { return rename(w, w.log.Bytes()[:n]) },
		"replaced by the same bytes": func(w *world, n int) error { return rename(w, w.log.Bytes()) },
		"cut, and went on past the old end": func(w *world, n int) error {
			w.log.Truncate(n)
			for i := range 9 {
				w.item(at(5+i), "t", owner("x"+strings.Repeat("x", i), "Something else."))
			}
			return os.WriteFile(w.grant.Path, w.log.Bytes(), 0o600)
		},
		"one word in the middle": func(w *world, n int) error {
			return os.WriteFile(w.grant.Path, bytes.Replace(w.log.Bytes(), []byte("no longer"), []byte("very much"), 1), 0o600)
		},
		"empty":     func(w *world, n int) error { return os.Truncate(w.grant.Path, 0) },
		"not a log": func(w *world, n int) error { return os.WriteFile(w.grant.Path, []byte("CANARY\n"), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			w, n := asked(t)
			from := w.read().Next
			if err := change(w, n); err != nil {
				t.Fatal(err)
			}
			if r, err := w.from(from); !errors.Is(err, ErrReplaced) || !reflect.DeepEqual(r, Result{}) {
				t.Fatalf("%+v, %v", r, err)
			}
		})
	}
	w, _ := asked(t)
	good := w.read().Next
	for _, bad := range []Checkpoint{{Inode: good.Inode}, {Inode: good.Inode, Size: -1, Sum: good.Sum}, {Size: good.Size, Sum: good.Sum}, {Inode: good.Inode, Size: maxFile + 1, Sum: good.Sum}, {Inode: good.Inode, Size: good.Size}} {
		if _, err := w.from(bad); !errors.Is(err, ErrReplaced) {
			t.Errorf("%+v was accepted: %v", bad, err)
		}
	}
}

func TestLostHistoryDuringARead(t *testing.T) {
	for name, change := range map[string]func(w *world, n int) error{
		"cut": func(w *world, n int) error { return os.Truncate(w.grant.Path, int64(n)) },
		"rewritten": func(w *world, n int) error {
			return os.WriteFile(w.grant.Path, bytes.Replace(w.log.Bytes(), []byte("no longer"), []byte("very much"), 1), 0o600)
		},
	} {
		w, n := asked(t)
		from := w.read().Next
		r, err := read(context.Background(), w.grant, from, since, until, func() {
			if err := change(w, n); err != nil {
				t.Fatal(err)
			}
		})
		if !errors.Is(err, ErrReplaced) || !reflect.DeepEqual(r, Result{}) {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
	}
	// Without a checkpoint, a change far from both ends is still noticed.
	w := noisy(t)
	w.save()
	r, err := read(context.Background(), w.grant, Checkpoint{}, since, until, func() {
		data := bytes.Replace(w.log.Bytes(), []byte("CANARY-LARGE"), []byte("OTHERS-LARGE"), 1)
		if err := os.WriteFile(w.grant.Path, append(data, "{}\n"...), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if !errors.Is(err, errChanged) || r.Items != nil {
		t.Errorf("%+v, %v", r, err)
	}
}
