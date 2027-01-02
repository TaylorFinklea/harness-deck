package threadsource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	thread = "01a2b404-31d8-73d3-bbbb-5948c6898471"
	other  = "01a2b404-31d8-73d3-bbbb-5948c6898472"
)

var (
	since = time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
	until = since.Add(6 * time.Hour)
)

type obj = map[string]any

// world is an invented home with one conversation being written.
type world struct {
	t     *testing.T
	home  string
	grant Grant
	meta  obj
	log   bytes.Buffer
	n     int
}

func newWorld(t *testing.T) *world {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, home: home, grant: Grant{Path: rolloutPath(home, thread), Checkout: filepath.Join(home, "work", "gallery"), Thread: thread, Host: host}}
	for _, dir := range []string{w.grant.Checkout, filepath.Dir(w.grant.Path)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.meta = obj{"id": thread, "session_id": thread, "timestamp": "2026-12-26T17:40:00Z", "cwd": w.grant.Checkout, "originator": "demo", "cli_version": "0.180.0",
		"source": "cli", "thread_source": "user", "model_provider": "openai", "history_mode": "paginated", "base_instructions": obj{"text": "CANARY-BASE"}}
	return w
}

func rolloutPath(home, id string) string {
	return filepath.Join(home, ".codex/sessions/2026/12/26/rollout-2026-12-26T11-40-00-"+id+".jsonl")
}

func (w *world) add(at time.Time, kind string, payload any) {
	data, err := json.Marshal(obj{"timestamp": at.Format("2006-01-02T15:04:05.000Z"), "ordinal": w.n, "type": kind, "payload": payload})
	if err != nil {
		w.t.Fatal(err)
	}
	w.n++
	w.log.Write(append(data, '\n'))
}

func (w *world) start() *world { w.add(since.Add(-time.Hour), "session_meta", w.meta); return w }

func (w *world) event(at time.Time, payload obj) { w.add(at, "event_msg", payload) }

func (w *world) item(at time.Time, turn string, item obj) {
	w.event(at, obj{"type": "item_completed", "thread_id": thread, "turn_id": turn, "item": item, "completed_at_ms": at.UnixMilli()})
}

// turn says that a turn ran in the checkout.
func (w *world) turn(at time.Time, id string) {
	w.add(at, "turn_context", obj{"turn_id": id, "cwd": w.grant.Checkout})
}

func owner(id, text string, more ...any) obj {
	return obj{"type": "UserMessage", "id": id, "content": append([]any{obj{"type": "text", "text": text, "text_elements": []any{}}}, more...)}
}

func lead(id, text, phase string) obj {
	return obj{"type": "AgentMessage", "id": id, "content": []any{obj{"type": "Text", "text": text}}, "phase": phase}
}

func at(minute int) time.Time { return since.Add(time.Duration(minute) * time.Minute) }

func (w *world) save() {
	w.t.Helper()
	if err := os.WriteFile(w.grant.Path, w.log.Bytes(), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) read() Result {
	w.t.Helper()
	w.save()
	r, err := Read(context.Background(), w.grant, Checkpoint{}, since, until)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// fails expects an error with nothing of the input in it, and an empty result.
func (w *world) fails(want error) {
	w.t.Helper()
	r, err := Read(context.Background(), w.grant, Checkpoint{}, since, until)
	if !errors.Is(err, want) || !reflect.DeepEqual(r, Result{}) {
		w.t.Fatalf("got %+v, %v; want %v", r, err, want)
	}
	if strings.Contains(err.Error(), w.home) || strings.Contains(err.Error(), "CANARY") {
		w.t.Fatalf("the error shows its input: %v", err)
	}
}

func texts(r Result) (out []string) {
	for _, i := range r.Items {
		out = append(out, i.Text)
	}
	return out
}

func expect(t *testing.T, r Result, skipped int, reason string, want ...string) {
	t.Helper()
	if got := texts(r); !slices.Equal(got, want) || r.Skipped != skipped || r.Reason != reason || r.Partial != (reason != "") {
		t.Fatalf("got %q, %d skipped, %q\nwant %q, %d skipped, %q", got, r.Skipped, r.Reason, want, skipped, reason)
	}
	if r.Commentary+r.WithheldUser+r.WithheldLead != r.Skipped || r.LastWithheldUser.IsZero() != (r.WithheldUser == 0) || r.LastWithheldLead.IsZero() != (r.WithheldLead == 0) {
		t.Fatalf("the counts do not add up: %+v", r)
	}
}

// noisy is a conversation with every kind of record the reader must pass over.
func noisy(t *testing.T) *world {
	w := newWorld(t).start()
	w.item(at(-30), "t0", owner("i0", "CANARY-BEFORE"))
	w.event(at(0), obj{"type": "task_started", "turn_id": "t1"})
	w.add(at(0), "turn_context", obj{"turn_id": "t1", "cwd": w.grant.Checkout, "user_instructions": "CANARY-INSTRUCTIONS"})
	w.add(at(0), "response_item", obj{"type": "message", "role": "developer", "content": []any{obj{"type": "input_text", "text": "CANARY-DEVELOPER"}}})
	w.add(at(1), "response_item", obj{"type": "message", "role": "user", "content": []any{obj{"type": "input_text", "text": "CANARY-DUPLICATE"}}})
	w.item(at(1), "t1", owner("i1", "Please resize the gallery images, but leave publishing alone."))
	w.event(at(1), obj{"type": "user_message", "message": "CANARY-DUPLICATE"})
	w.item(at(2), "t1", obj{"type": "Reasoning", "id": "r1", "summary_text": []string{"CANARY-REASONING"}, "raw_content": []any{}})
	w.item(at(3), "t1", lead("i2", "CANARY-COMMENTARY", "commentary"))
	w.item(at(4), "t1", obj{"type": "CommandExecution", "id": "c1", "command": []string{"run", "CANARY-COMMAND"}, "aggregated_output": "CANARY-OUTPUT", "exit_code": 0})
	w.item(at(4), "t1", obj{"type": "HookPrompt", "id": "h1", "fragments": []any{obj{"text": "CANARY-HOOK"}}})
	w.add(at(5), "response_item", obj{"type": "function_call_output", "output": "CANARY-LARGE" + strings.Repeat("x", 13<<20)})
	w.add(at(6), "compacted", obj{"message": "CANARY-SUMMARY", "replacement_history": []any{obj{"type": "message", "text": "CANARY-HISTORY"}}})
	w.item(at(6), "t1", obj{"type": "ContextCompaction", "id": "k1"})
	w.item(at(7), "t1", owner("i3", "CANARY-WITH-IMAGE", obj{"type": "image", "image_url": "data:image/png;base64,CANARY"}))
	w.item(at(8), "t1", lead("i4", "The images are resized. Publishing is untouched.\n\n- `gallery/list.go` has the new sizes\n- One album still needs a font", "final_answer"))
	w.event(at(8), obj{"type": "agent_message", "message": "CANARY-DUPLICATE", "phase": "final_answer"})
	w.event(at(8), obj{"type": "task_complete", "turn_id": "t1", "last_agent_message": "CANARY-LAST"})
	w.item(until, "t2", owner("i5", "CANARY-AFTER"))
	return w
}

func TestReadsOnlyTheMessagesOfTheWindow(t *testing.T) {
	w := noisy(t)
	r := w.read()
	expect(t, r, 2, "", "Please resize the gallery images, but leave publishing alone.",
		"The images are resized. Publishing is untouched.\n\n- `gallery/list.go` has the new sizes\n- One album still needs a font")
	if a, b := r.Items[0], r.Items[1]; a.Role != "user" || b.Role != "lead" || !a.At.Equal(at(1)) || a.At.Location() != time.UTC || a.ID == b.ID {
		t.Fatalf("wrong items: %+v", r.Items)
	}
	if strings.Contains(fmt.Sprintf("%+v", r), "CANARY") {
		t.Fatal("excluded content was returned")
	}
	for _, i := range r.Items {
		if strings.Contains(i.ID, thread) || strings.Contains(i.ID, "t1") || strings.Contains(i.ID, "i1") {
			t.Fatalf("the ID is not opaque: %s", i.ID)
		}
	}
	w.turn(at(9), "t3")
	w.item(at(9), "t3", owner("i6", "Thanks."))
	if again := w.read(); len(again.Items) != 3 || again.Items[0].ID != r.Items[0].ID || again.Items[1].ID != r.Items[1].ID {
		t.Fatal("the IDs changed between reads")
	}
}

func TestSinceIsInsideAndUntilIsNot(t *testing.T) {
	w := newWorld(t).start()
	w.turn(at(-1), "t")
	w.item(since.Add(-time.Millisecond), "t", owner("a", "Early."))
	w.item(since, "t", owner("b", "First."))
	w.item(until.Add(-time.Millisecond), "t", owner("c", "Last."))
	w.item(until, "t", owner("d", "Late."))
	expect(t, w.read(), 0, "", "First.", "Last.")
}

func TestOtherConversationsAreNotTouched(t *testing.T) {
	w := noisy(t)
	path := rolloutPath(w.home, other)
	if err := os.WriteFile(path, []byte("CANARY-OTHER"), 0); err != nil {
		t.Fatal(err)
	}
	if r := w.read(); len(r.Items) != 2 || r.Partial {
		t.Fatalf("got %+v", r)
	}
	w.grant.Path = path
	w.fails(errGrant)
}

func TestRefusesAGrantThatDoesNotFit(t *testing.T) {
	for name, change := range map[string]func(*Grant){
		"no host":       func(g *Grant) { g.Host = "" },
		"thread":        func(g *Grant) { g.Thread = other },
		"not a UUID":    func(g *Grant) { g.Thread = strings.ToUpper(thread) },
		"relative":      func(g *Grant) { g.Path = strings.TrimPrefix(g.Path, "/") },
		"dots":          func(g *Grant) { g.Path = strings.Replace(g.Path, "/12/26/", "/12/../12/26/", 1) },
		"double slash":  func(g *Grant) { g.Path = strings.Replace(g.Path, "/12/26/", "/12//26/", 1) },
		"archived":      func(g *Grant) { g.Path = strings.Replace(g.Path, "/sessions/", "/archived_sessions/", 1) },
		"another date":  func(g *Grant) { g.Path = strings.Replace(g.Path, "/12/26/", "/12/25/", 1) },
		"another home":  func(g *Grant) { g.Path = "/elsewhere" + g.Path },
		"other ending":  func(g *Grant) { g.Path += ".bak" },
		"trailing line": func(g *Grant) { g.Path += "\n" },
	} {
		t.Run(name, func(t *testing.T) {
			w := noisy(t)
			w.save()
			change(&w.grant)
			w.fails(errGrant)
		})
	}
	w := noisy(t)
	w.save()
	host := w.grant.Host
	w.grant.Host = "elsewhere.invalid"
	w.fails(errHost)
	w.grant.Host = host
	for _, v := range [][2]time.Time{{{}, until}, {until, since}, {since, since}} {
		if _, err := Read(context.Background(), w.grant, Checkpoint{}, v[0], v[1]); !errors.Is(err, errWindow) {
			t.Fatalf("got %v", err)
		}
	}
}

func TestRefusesAnUnsafeCheckout(t *testing.T) {
	for name, path := range map[string]string{"missing": "work/none", "link": "link", "unclean": "work/../work/gallery", "file": "file", "parent": "work"} {
		t.Run(name, func(t *testing.T) {
			w := noisy(t)
			w.save()
			if err := errors.Join(os.Symlink(w.grant.Checkout, filepath.Join(w.home, "link")), os.WriteFile(filepath.Join(w.home, "file"), nil, 0o600)); err != nil {
				t.Fatal(err)
			}
			want := errCheckout
			if w.grant.Checkout = w.home + "/" + path; name == "parent" { // real, but not where it ran
				want = errIdentity
			}
			w.fails(want)
		})
	}
}

func TestRefusesAnUnsafeFile(t *testing.T) {
	for name, change := range map[string]func(path string) error{
		"missing":   os.Remove,
		"hard link": func(p string) error { return os.Link(p, p+".second") },
		"link":      func(p string) error { return errors.Join(os.Rename(p, p+".real"), os.Symlink(p+".real", p)) },
		"linked folder": func(p string) error {
			day := filepath.Dir(p)
			return errors.Join(os.Rename(day, day+"-real"), os.Symlink("26-real", day))
		},
		"writable by others":    func(p string) error { return os.Chmod(p, 0o666) },
		"folder others can use": func(p string) error { return os.Chmod(filepath.Dir(p), 0o777) },
		"folder":                func(p string) error { return errors.Join(os.Remove(p), os.Mkdir(p, 0o700)) },
		"pipe":                  func(p string) error { return errors.Join(os.Remove(p), syscall.Mkfifo(p, 0o600)) },
	} {
		t.Run(name, func(t *testing.T) {
			w := noisy(t)
			w.save()
			if err := change(w.grant.Path); err != nil {
				t.Fatal(err)
			}
			w.fails(errUnsafe)
		})
	}
	w := noisy(t)
	w.save()
	if err := os.Truncate(w.grant.Path, maxFile+1); err != nil { // sparse
		t.Fatal(err)
	}
	w.fails(errTooLarge)
}

func TestRefusesOtherMetadata(t *testing.T) {
	for name, c := range map[string]struct {
		key   string
		value any
		want  error
	}{
		"thread":        {"id", other, errIdentity},
		"session":       {"session_id", other, errIdentity},
		"folder":        {"cwd", "/elsewhere", errIdentity},
		"source":        {"source", "exec", ErrForm},
		"agent":         {"source", obj{"subagent": obj{"thread_spawn": obj{"parent_thread_id": other}}}, ErrForm},
		"thread source": {"thread_source", "subagent", ErrForm},
		"history":       {"history_mode", "legacy", ErrForm},
		"no history":    {"history_mode", nil, ErrForm},
		"fork":          {"forked_from_id", other, ErrForm},
		"parent":        {"parent_thread_id", other, ErrForm},
		"base":          {"history_base", obj{"thread_id": other}, ErrForm},
		"old version":   {"cli_version", "0.177.9", ErrForm},
		"new version":   {"cli_version", "0.181.0", ErrForm},
		"test version":  {"cli_version", "0.180.0-alpha.1", ErrForm},
		"wrong type":    {"id", 7, errMetadata},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.meta[c.key] = c.value
			w.start()
			w.item(at(1), "t", owner("a", "CANARY"))
			w.save()
			w.fails(c.want)

			w = newWorld(t).start() // the same thing further on
			w.item(at(1), "t", owner("a", "CANARY"))
			w.meta[c.key] = c.value
			w.start()
			w.save()
			w.fails(c.want)
		})
	}
	for name, text := range map[string]string{"empty": "", "damaged": "{\n", "no new line": `{"type":"session_meta"}`, "blank": "\n"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.log.WriteString(text)
			w.save()
			w.fails(errMetadata)
		})
	}
	w := newWorld(t)
	w.item(at(1), "t", owner("a", "CANARY"))
	w.save()
	w.fails(errMetadata)

	for _, v := range []string{"0.178.0", "0.179.2"} {
		w := newWorld(t)
		w.meta["cli_version"] = v
		w.start()
		w.turn(at(1), "t")
		w.item(at(1), "t", owner("a", "Hello."))
		w.start() // Codex can repeat the metadata of the same conversation
		expect(t, w.read(), 0, "", "Hello.")
	}
}

func TestAMessageOfAnotherThreadIsAConflict(t *testing.T) {
	w := noisy(t)
	w.event(at(10), obj{"type": "item_completed", "thread_id": other, "turn_id": "t9", "item": owner("z", "CANARY"), "completed_at_ms": at(10).UnixMilli()})
	w.save()
	w.fails(errIdentity)
}

func TestAnyCompletedItemOfAnotherThreadIsAConflict(t *testing.T) {
	for name, item := range map[string]any{
		"command":   obj{"type": "CommandExecution", "id": "c", "command": []string{"CANARY"}},
		"reasoning": obj{"type": "Reasoning", "id": "r", "summary_text": []string{"CANARY"}},
		"unknown":   obj{"type": "Novelty"},
		"damaged":   "CANARY",
		"none":      nil,
	} {
		t.Run(name, func(t *testing.T) {
			w := noisy(t)
			w.event(at(10), obj{"type": "item_completed", "thread_id": other, "turn_id": "t9", "item": item, "completed_at_ms": "CANARY"})
			w.save()
			w.fails(errIdentity)
		})
	}
}

func TestTurnsWithoutAUsableFolderAreLeftOut(t *testing.T) {
	for name, context := range map[string]obj{
		"empty":      {"turn_id": "t1", "cwd": ""},
		"null":       {"turn_id": "t1", "cwd": nil},
		"missing":    {"turn_id": "t1"},
		"wrong type": {"cwd": 7, "turn_id": "t1"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).start()
			w.add(at(1), "turn_context", context)
			w.item(at(1), "t1", owner("a", "CANARY"))
			w.item(at(2), "t1", lead("b", "CANARY", "final_answer"))
			w.turn(at(3), "t2")
			w.item(at(3), "t2", owner("c", "Here."))
			w.turn(at(4), "t1") // does not undo it
			r := w.read()
			expect(t, r, 2, gapContext, "Here.")
			if r.WithheldUser != 1 || r.WithheldLead != 1 || !r.LastWithheldUser.Equal(at(1)) || !r.LastWithheldLead.Equal(at(2)) {
				t.Fatalf("got %+v", r)
			}
		})
	}
	t.Run("before the window", func(t *testing.T) {
		w := newWorld(t).start()
		w.add(at(-20), "turn_context", obj{"turn_id": "t1", "cwd": ""})
		w.item(at(-10), "t1", owner("a", "Early."))
		w.turn(at(1), "t2")
		w.item(at(1), "t2", owner("b", "Here."))
		expect(t, w.read(), 0, "", "Here.")
		w.item(at(2), "t1", owner("c", "CANARY"))
		expect(t, w.read(), 1, gapContext, "Here.")
	})
	t.Run("damaged record", func(t *testing.T) {
		w := newWorld(t).start()
		w.log.WriteString(`{"timestamp":7,"ordinal":"x","type":"turn_context","payload":{"turn_id":"t1","cwd":"/elsewhere"}}` + "\n")
		w.item(at(1), "t1", owner("a", "CANARY"))
		w.turn(at(2), "t2")
		w.item(at(2), "t2", owner("b", "Here."))
		expect(t, w.read(), 1, gapInvalid, "Here.")
	})
	t.Run("damaged record of the checkout", func(t *testing.T) {
		w := newWorld(t).start()
		fmt.Fprintf(&w.log, `{"timestamp":7,"type":"turn_context","payload":{"turn_id":"t1","cwd":%q}}`+"\n", w.grant.Checkout)
		w.item(at(1), "t1", owner("a", "One."))
		w.turn(at(2), "t2")
		w.item(at(2), "t2", owner("b", "Here."))
		expect(t, w.read(), 1, gapInvalid+" "+gapContext, "Here.")
		w.turn(at(3), "t1") // a valid one can still follow
		expect(t, w.read(), 0, gapInvalid, "One.", "Here.")
	})
	for name, context := range map[string]any{
		"no turn":      obj{"cwd": "/elsewhere"},
		"no turn here": obj{"cwd": "CHECKOUT"},
		"odd turn":     obj{"turn_id": 7, "cwd": "CHECKOUT"},
		"long turn":    obj{"turn_id": strings.Repeat("t", maxID+1), "cwd": "CHECKOUT"},
		"nothing":      nil,
		"text":         "CANARY",
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).start()
			if c, ok := context.(obj); ok && c["cwd"] == "CHECKOUT" {
				c["cwd"] = w.grant.Checkout
			}
			w.item(at(1), "t1", owner("a", "CANARY"))
			w.add(at(2), "turn_context", context)
			w.save()
			w.fails(errIdentity)
		})
	}
}

// The metadata of the conversation and the other turns do not vouch for a turn.
func TestATurnWithoutAContextIsLeftOut(t *testing.T) {
	w := newWorld(t).start()
	w.item(at(-10), "t0", owner("z", "Early.")) // outside the window, so no gap
	w.turn(at(1), "t1")
	w.item(at(1), "t1", owner("a", "Publish it."))
	expect(t, w.read(), 0, "", "Publish it.")

	w.item(at(2), "t2", owner("b", "Hold off, CANARY."))
	w.item(at(3), "t2", lead("c", "CANARY", "final_answer"))
	w.item(at(4), "t2", lead("d", "CANARY", "commentary"))
	w.turn(at(5), "t3")
	w.item(at(5), "t3", lead("e", "Here.", "final_answer"))
	r := w.read()
	expect(t, r, 3, gapContext, "Publish it.", "Here.")
	if r.WithheldUser != 1 || r.WithheldLead != 1 || r.Commentary != 1 || !r.LastWithheldUser.Equal(at(2)) || !r.LastWithheldLead.Equal(at(3)) {
		t.Fatalf("got %+v", r)
	}
	if strings.Contains(fmt.Sprintf("%+v", r), "CANARY") {
		t.Fatal("withheld content was returned")
	}
}

func TestAContextCanFollowItsMessages(t *testing.T) {
	w := newWorld(t).start()
	w.item(at(1), "t1", owner("a", "One."))
	w.turn(at(2), "t2")
	w.item(at(2), "t2", owner("b", "Two."))
	expect(t, w.read(), 1, gapContext, "Two.")
	w.turn(at(3), "t1")
	expect(t, w.read(), 0, "", "One.", "Two.")
	w.add(at(4), "turn_context", obj{"turn_id": "t1", "cwd": "/elsewhere"}) // mixed
	expect(t, w.read(), 1, "", "Two.")
}

// An approval must not look current when what followed it was left out.
func TestAWithheldCorrectionIsVisible(t *testing.T) {
	image := obj{"type": "image", "image_url": "data:image/png;base64,CANARY"}
	for name, c := range map[string]struct {
		add    func(*world)
		reason string
	}{
		"quote": {func(w *world) {
			w.item(at(2), "t", owner("b", `Hold off, CANARY says "wait until the backup is done".`))
		}, ""},
		"screenshot": {func(w *world) { w.item(at(2), "t", owner("b", "Hold off, CANARY.", image)) }, ""},
		"log":        {func(w *world) { w.item(at(2), "t", owner("b", "Hold off:\n```\nCANARY\n```")) }, ""},
		"folder": {func(w *world) {
			w.item(at(2), "u", owner("b", "Hold off, CANARY."))
			w.add(at(2), "turn_context", obj{"turn_id": "u", "cwd": "/elsewhere"})
		}, ""},
		"no identity": {func(w *world) { w.item(at(2), "", owner("b", "Hold off, CANARY.")) }, gapMessage},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).start()
			w.turn(at(1), "t")
			w.item(at(1), "t", owner("a", "Publish it."))
			c.add(w)
			w.item(at(3), "t", lead("c", "CANARY", "commentary"))
			r := w.read()
			expect(t, r, 2, c.reason, "Publish it.")
			if r.WithheldUser != 1 || r.WithheldLead != 0 || r.Commentary != 1 || !r.LastWithheldUser.Equal(at(2)) || r.LastWithheldUser.Location() != time.UTC {
				t.Fatalf("got %+v", r)
			}
			if strings.Contains(fmt.Sprintf("%+v", r), "CANARY") {
				t.Fatal("withheld content was returned")
			}
		})
	}
}

func TestWithheldAnswersAreCountedApartFromCommentary(t *testing.T) {
	w := newWorld(t).start()
	w.turn(at(1), "t")
	w.item(at(4), "t", lead("a", "`CANARY --x`", "final_answer")) // completed later than the next one
	w.item(at(2), "t", lead("b", "`CANARY --x`", "final_answer"))
	w.item(at(3), "t", lead("c", "CANARY", "new_phase"))
	w.item(at(5), "t", lead("d", "CANARY", "commentary"))
	r := w.read()
	expect(t, r, 4, "")
	if r.WithheldLead != 3 || r.Commentary != 1 || !r.LastWithheldLead.Equal(at(4)) {
		t.Fatalf("got %+v", r)
	}
}

func TestTurnsInAnotherFolderAreLeftOut(t *testing.T) {
	w := newWorld(t).start()
	w.item(at(1), "t1", owner("a", "CANARY-ELSEWHERE"))
	w.add(at(1), "turn_context", obj{"turn_id": "t1", "cwd": "/elsewhere"})
	w.add(at(2), "turn_context", obj{"turn_id": "t2", "cwd": "file://" + w.grant.Checkout})
	w.item(at(2), "t2", owner("b", "Here."))
	expect(t, w.read(), 1, "", "Here.")
	w.add(at(3), "turn_context", obj{"cwd": "/elsewhere"})
	w.save()
	w.fails(errIdentity)
}

func TestGapsAreVisibleAndCostNoOtherMessage(t *testing.T) {
	bare := func(change func(payload, item obj)) func(*world) {
		return func(w *world) {
			item := owner("x", "CANARY")
			p := obj{"type": "item_completed", "thread_id": thread, "turn_id": "t", "item": item, "completed_at_ms": at(2).UnixMilli()}
			change(p, item)
			w.event(at(2), p)
		}
	}
	for name, c := range map[string]struct {
		add     func(*world)
		skipped int
		reason  string
	}{
		"damaged":        {func(w *world) { w.log.WriteString("{CANARY\n") }, 0, gapInvalid},
		"blank":          {func(w *world) { w.log.WriteString("\n") }, 0, gapInvalid},
		"too large":      {func(w *world) { w.log.WriteString(strings.Repeat("x", maxRecord+1) + "\n") }, 0, gapLarge},
		"unknown kind":   {func(w *world) { w.add(at(2), "novelty", obj{"text": "CANARY"}) }, 0, gapKind},
		"number missing": {func(w *world) { w.n++ }, 0, gapOrder},
		"no payload":     {func(w *world) { w.add(at(2), "event_msg", nil) }, 0, gapInvalid},
		"no time":        {bare(func(p, _ obj) { delete(p, "completed_at_ms") }), 1, gapMessage},
		"no turn":        {bare(func(p, _ obj) { delete(p, "turn_id") }), 1, gapMessage},
		"no thread":      {bare(func(p, _ obj) { delete(p, "thread_id") }), 1, gapMessage},
		"no item ID":     {bare(func(_, i obj) { delete(i, "id") }), 1, gapMessage},
		"no content":     {bare(func(_, i obj) { delete(i, "content") }), 1, gapMessage},
		"odd content":    {bare(func(_, i obj) { i["content"] = "CANARY" }), 1, gapMessage},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).start()
			w.turn(at(1), "t")
			w.item(at(1), "t", owner("a", "One."))
			c.add(w)
			w.item(at(3), "t", owner("b", "Two."))
			expect(t, w.read(), c.skipped, c.reason, "One.", "Two.")
		})
	}
	t.Run("before the window", func(t *testing.T) {
		w := newWorld(t).start()
		w.turn(at(-20), "t")
		w.log.WriteString("{\n")
		w.item(at(-10), "t", owner("a", "Early."))
		w.item(at(1), "t", owner("b", "One."))
		expect(t, w.read(), 0, "", "One.")
	})
	t.Run("last record cut", func(t *testing.T) {
		w := newWorld(t).start()
		w.turn(at(1), "t")
		w.item(at(1), "t", owner("a", "One."))
		w.item(at(2), "t", owner("b", "CANARY"))
		w.log.Truncate(w.log.Len() - 1)
		expect(t, w.read(), 0, gapTail, "One.")
	})
}

// Codex notes what a turn used between its messages. That is no message, so it
// is no gap, but its record still counts and it hides nothing else.
func TestTokenAccountingIsNoGap(t *testing.T) {
	usage := func(w *world, minute int) {
		w.add(at(minute), "token_usage_record", obj{"turn_id": "t", "cwd": "/CANARY-FOLDER", "model": "CANARY-MODEL", "note": "CANARY-USAGE",
			"usage": obj{"input_tokens": 1200, "cached_input_tokens": 800, "output_tokens": 90, "total_tokens": 1290}})
	}
	for name, c := range map[string]struct {
		add    func(*world)
		reason string
	}{
		"alone":            {func(*world) {}, ""},
		"unknown kind":     {func(w *world) { w.add(at(3), "novelty", obj{"text": "CANARY"}) }, gapKind},
		"similar kind":     {func(w *world) { w.add(at(3), "token_usage_records", obj{"text": "CANARY"}) }, gapKind},
		"number missing":   {func(w *world) { w.n++ }, gapOrder},
		"damaged":          {func(w *world) { w.log.WriteString(`{"type":"token_usage_record","payload":{"note":"CANARY"` + "\n") }, gapInvalid},
		"unusable number":  {func(w *world) { w.log.WriteString(`{"type":"token_usage_record","ordinal":"CANARY"}` + "\n") }, gapInvalid},
		"damaged and kind": {func(w *world) { w.log.WriteString("{CANARY\n"); w.add(at(3), "novelty", nil) }, gapInvalid + " " + gapKind},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).start()
			w.turn(at(1), "t")
			usage(w, 1)
			w.item(at(1), "t", owner("a", "Please resize the images."))
			usage(w, 2)
			usage(w, 2)
			c.add(w)
			usage(w, 3)
			w.item(at(4), "t", lead("b", "The images are resized.", "final_answer"))
			usage(w, 4)
			r := w.read()
			expect(t, r, 0, c.reason, "Please resize the images.", "The images are resized.")
			if r.Undated() != (c.reason != "") {
				t.Fatalf("undated is %t with %q", r.Undated(), r.Reason)
			}
			if strings.Contains(fmt.Sprintf("%+v", r), "CANARY") {
				t.Fatal("excluded content was returned")
			}
		})
	}
	t.Run("rolled back", func(t *testing.T) {
		w := newWorld(t).start()
		w.turn(at(1), "t")
		w.item(at(1), "t", owner("a", "CANARY-WITHDRAWN"))
		w.n = 1
		usage(w, 2)
		expect(t, w.read(), 1, gapRewound)
	})
	t.Run("no context", func(t *testing.T) {
		w := newWorld(t).start()
		usage(w, 1)
		w.item(at(1), "t", owner("a", "CANARY"))
		expect(t, w.read(), 1, gapContext)
	})
}

// The clock of the machine can step back, so a record dated before the window can
// follow one from inside it. It says nothing about a gap in between.
func TestALaterRecordWithAnEarlierTimeHidesNoGap(t *testing.T) {
	old := func(w *world) { w.add(at(-5), "token_usage_record", nil) }
	novelty := func(minute int) func(*world) {
		return func(w *world) { w.add(at(minute), "novelty", obj{"text": "CANARY"}) }
	}
	damaged := func(w *world) { w.log.WriteString("{CANARY\n") }
	inside := func(w *world) { w.add(at(0), "token_usage_record", nil) }
	for name, c := range map[string]struct {
		add    []func(*world)
		reason string
	}{
		"first in the window":        {[]func(*world){novelty(0), old}, gapKind},
		"after one in the window":    {[]func(*world){inside, damaged, old}, gapInvalid},
		"number missing":             {[]func(*world){inside, func(w *world) { w.n++ }, old}, gapOrder},
		"itself dated earlier":       {[]func(*world){inside, old, novelty(-4), old}, gapKind},
		"several steps back":         {[]func(*world){inside, old, damaged, old, novelty(1), old}, gapInvalid + " " + gapKind},
		"no gap":                     {[]func(*world){inside, old, old}, ""},
		"all before the window":      {[]func(*world){damaged, old, novelty(-4), old}, ""},
		"before, then in the window": {[]func(*world){damaged, old, novelty(0), old}, gapKind},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).start()
			w.turn(at(-10), "t")
			for _, add := range c.add {
				add(w)
			}
			w.item(at(2), "t", lead("a", "The images are resized.", "final_answer"))
			r := w.read()
			expect(t, r, 0, c.reason, "The images are resized.")
			if r.Undated() != (c.reason != "") {
				t.Fatalf("undated is %t with %q", r.Undated(), r.Reason)
			}
		})
	}
}

// A record without a kind is damaged, but its time still tells where it is.
func TestARecordWithoutAKindKeepsItsTime(t *testing.T) {
	untyped := func(minute int, fields string) func(*world) {
		return func(w *world) {
			fmt.Fprintf(&w.log, `{"timestamp":%q,"payload":{"text":"CANARY"}%s}`+"\n", at(minute).Format(time.RFC3339Nano), fields)
		}
	}
	raw := func(line string) func(*world) { return func(w *world) { w.log.WriteString(line + "\n") } }
	old := func(w *world) { w.add(at(-5), "session_meta", w.meta) }
	numbered := func(w *world) { untyped(0, fmt.Sprintf(`,"ordinal":%d`, w.n))(w); w.n++ }
	for name, c := range map[string]struct {
		add    []func(*world)
		reason string
	}{
		"missing":                   {[]func(*world){untyped(0, ""), old}, gapInvalid},
		"empty":                     {[]func(*world){untyped(0, `,"type":""`), old}, gapInvalid},
		"not a word":                {[]func(*world){untyped(0, `,"type":7`), old}, gapInvalid},
		"with a number":             {[]func(*world){numbered, old}, gapInvalid + " " + gapOrder},
		"after the window":          {[]func(*world){untyped(600, ""), old}, gapInvalid},
		"then another gap":          {[]func(*world){untyped(0, ""), old, func(w *world) { w.add(at(-4), "novelty", nil) }, old}, gapInvalid + " " + gapKind},
		"after an undated gap":      {[]func(*world){raw("{CANARY"), untyped(0, ""), old}, gapInvalid},
		"old":                       {[]func(*world){untyped(-6, "")}, ""},
		"old, then an earlier one":  {[]func(*world){untyped(-4, ""), old}, ""},
		"old, after an undated gap": {[]func(*world){raw("{CANARY"), untyped(-6, "")}, ""},
		"no time, then old":         {[]func(*world){raw(`{"payload":{}}`), old}, ""},
		"no time, then inside":      {[]func(*world){raw(`{"payload":{}}`)}, gapInvalid},
		"unusable time, then old":   {[]func(*world){raw(`{"timestamp":"CANARY"}`), old}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).start()
			w.turn(at(-10), "t")
			for _, add := range c.add {
				add(w)
			}
			w.item(at(2), "t", lead("a", "The images are resized.", "final_answer"))
			r := w.read()
			expect(t, r, 0, c.reason, "The images are resized.")
			if r.Undated() != (c.reason != "") {
				t.Fatalf("undated is %t with %q", r.Undated(), r.Reason)
			}
		})
	}
	t.Run("is no metadata", func(t *testing.T) {
		w := newWorld(t)
		data, err := json.Marshal(obj{"timestamp": at(0), "ordinal": 0, "payload": w.meta})
		if err != nil {
			t.Fatal(err)
		}
		w.log.Write(append(data, '\n'))
		w.start()
		w.save()
		w.fails(errMetadata)
	})
	t.Run("is no context", func(t *testing.T) {
		w := newWorld(t).start()
		untyped(0, fmt.Sprintf(`,"payload":{"turn_id":"t","cwd":%q}`, w.grant.Checkout))(w)
		w.item(at(2), "t", owner("a", "CANARY"))
		expect(t, w.read(), 1, gapInvalid+" "+gapContext)
	})
}

// An item also says when it was completed. That counts when its record has no time.
func TestACompletedItemWithoutARecordTimeHidesNoGap(t *testing.T) {
	for name, c := range map[string]struct {
		minute int
		item   obj
		reason string
		want   []string
	}{
		"message":   {1, lead("a", "The images are resized.", "final_answer"), gapInvalid, []string{"The images are resized."}},
		"tool":      {1, obj{"type": "CommandExecution", "id": "c"}, gapInvalid, nil},
		"old":       {-6, lead("a", "CANARY", "final_answer"), "", nil},
		"old, tool": {-6, obj{"type": "CommandExecution", "id": "c"}, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).start()
			w.turn(at(-10), "t")
			data, err := json.Marshal(obj{"ordinal": w.n, "type": "event_msg", "payload": obj{"type": "item_completed",
				"thread_id": thread, "turn_id": "t", "item": c.item, "completed_at_ms": at(c.minute).UnixMilli()}})
			if err != nil {
				t.Fatal(err)
			}
			w.n++
			w.log.Write(append(data, '\n'))
			w.log.WriteString("{CANARY\n")
			w.add(at(-5), "token_usage_record", nil)
			expect(t, w.read(), 0, c.reason, c.want...)
		})
	}
}

func TestARollbackDropsWhatCameBefore(t *testing.T) {
	for name, back := range map[string]func(*world){
		"event":   func(w *world) { w.event(at(2), obj{"type": "thread_rolled_back", "num_turns": 1}) },
		"numbers": func(w *world) { w.n = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).start()
			w.turn(at(1), "t")
			w.item(at(1), "t", owner("a", "CANARY-WITHDRAWN"))
			back(w)
			w.item(at(3), "t", owner("b", "Now."))
			// The context may have been withdrawn as well.
			expect(t, w.read(), 2, gapRewound+" "+gapContext)
			w.turn(at(4), "u")
			w.item(at(4), "u", owner("c", "Next."))
			expect(t, w.read(), 2, gapRewound+" "+gapContext, "Next.")
			w.turn(at(5), "t")
			expect(t, w.read(), 1, gapRewound, "Now.", "Next.")
		})
	}
}

func TestRepeatedAndConflictingIdentities(t *testing.T) {
	w := newWorld(t).start()
	w.turn(at(1), "t")
	w.item(at(1), "t", owner("a", "One."))
	w.item(at(1), "t", owner("a", "One."))
	w.turn(at(2), "u")
	w.item(at(2), "u", owner("a", "Same item name in another turn."))
	expect(t, w.read(), 0, "", "One.", "Same item name in another turn.")
	w.item(at(3), "t", owner("a", "CANARY"))
	r := w.read()
	expect(t, r, 2, gapClash, "Same item name in another turn.")
	if r.WithheldUser != 2 || !r.LastWithheldUser.Equal(at(3)) {
		t.Fatalf("got %+v", r)
	}
}

func TestKeepsOnlyTheLatestMessages(t *testing.T) {
	w := newWorld(t).start()
	w.turn(at(0), "t")
	for i := range 300 {
		w.item(at(i), "t", owner(fmt.Sprint(i), fmt.Sprintf("Message %d.", i)))
	}
	r := w.read()
	if len(r.Items) != maxItems || r.Items[0].Text != "Message 180." || r.Items[maxItems-1].Text != "Message 299." || r.Skipped != 180 || r.Reason != gapLimit {
		t.Fatalf("got %d items, %d skipped, %q", len(r.Items), r.Skipped, r.Reason)
	}
}

func TestTheLatestMessagesAreChosenAfterTheExclusions(t *testing.T) {
	w := newWorld(t).start()
	w.turn(at(0), "here")
	for i := range maxItems {
		w.item(at(i), "here", owner(fmt.Sprint(i), fmt.Sprintf("Message %d.", i)))
	}
	for i := range 2 * maxItems {
		w.item(at(maxItems).Add(time.Duration(i)*time.Second), "away", owner(fmt.Sprint(i), "CANARY"))
	}
	w.add(at(130), "turn_context", obj{"turn_id": "away", "cwd": "/elsewhere"}) // known only now
	r := w.read()
	if len(r.Items) != maxItems || r.Items[0].Text != "Message 0." || r.Skipped != 2*maxItems || r.WithheldUser != 2*maxItems || r.Partial {
		t.Fatalf("got %d items, %d skipped, %q", len(r.Items), r.Skipped, r.Reason)
	}
}

func TestCandidatesAreBounded(t *testing.T) {
	big, n := strings.Repeat("x", maxText), 2*maxHeld/maxText
	fill := func(s *scan, turn string) {
		for i := range n {
			s.keep(kept{Item{ID: fmt.Sprint(turn, i), Role: "user", Text: big, At: at(i)}, turn})
			if s.held > maxHeld || len(s.kept)*maxText > maxHeld {
				t.Fatalf("%d bytes are held", s.held)
			}
		}
	}
	s := newScan(Grant{}, since, until)
	fill(s, "t")
	s.here["t"] = true // known only now, so being unknown must not have cost any
	r := s.result()
	if len(r.Items) != maxItems || !r.Items[maxItems-1].At.Equal(at(n-1)) || r.Skipped != n-maxItems || r.Reason != gapLimit {
		t.Fatalf("got %d items, %d skipped, %q", len(r.Items), r.Skipped, r.Reason)
	}

	// What is already known to be excluded goes first.
	s = newScan(Grant{}, since, until)
	s.keep(kept{Item{ID: "a", Role: "user", Text: "Here.", At: at(0)}, "t"})
	s.here["t"], s.elsewhere["away"] = true, true
	fill(s, "away")
	expect(t, s.result(), n, "", "Here.")
}

func TestNoticesAChangeDuringTheRead(t *testing.T) {
	for name, c := range map[string]struct {
		change func(w *world) error
		want   error
	}{
		"replaced": {func(w *world) error {
			return errors.Join(os.WriteFile(w.grant.Path+".new", w.log.Bytes(), 0o600), os.Rename(w.grant.Path+".new", w.grant.Path))
		}, errChanged},
		"removed":   {func(w *world) error { return os.Remove(w.grant.Path) }, errChanged},
		"truncated": {func(w *world) error { return os.Truncate(w.grant.Path, 100) }, errChanged},
		"rewritten": {func(w *world) error {
			data := bytes.Replace(w.log.Bytes(), []byte("untouched"), []byte("published"), 1)
			return os.WriteFile(w.grant.Path, append(data, "{}\n"...), 0o600)
		}, errChanged},
		"checkout": {func(w *world) error {
			return errors.Join(os.Rename(w.grant.Checkout, w.grant.Checkout+"-old"), os.Mkdir(w.grant.Checkout, 0o700))
		}, errCheckout},
	} {
		t.Run(name, func(t *testing.T) {
			w := noisy(t)
			w.save()
			r, err := read(context.Background(), w.grant, Checkpoint{}, since, until, func() {
				if err := c.change(w); err != nil {
					t.Fatal(err)
				}
			})
			if !errors.Is(err, c.want) || r.Items != nil {
				t.Fatalf("got %+v, %v", r, err)
			}
		})
	}
	w := noisy(t)
	w.save()
	r, err := read(context.Background(), w.grant, Checkpoint{}, since, until, func() {
		w.item(at(20), "t9", owner("new", "CANARY"))
		w.save()
	})
	if err != nil || len(r.Items) != 2 || r.Reason != gapGrew {
		t.Fatalf("got %+v, %v", r, err)
	}
}

func TestStopsWhenCanceled(t *testing.T) {
	w := noisy(t)
	w.save()
	ctx, cancel := context.WithCancel(context.Background())
	if r, err := read(ctx, w.grant, Checkpoint{}, since, until, cancel); !errors.Is(err, context.Canceled) || r.Items != nil {
		t.Fatalf("got %+v, %v", r, err)
	}
	if _, err := Read(ctx, w.grant, Checkpoint{}, since, until); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	s := newScan(w.grant, since, until)
	if err := s.file(ctx, bytes.NewReader(w.log.Bytes()), int64(w.log.Len())); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	s = newScan(w.grant, since, until)
	if err := s.file(context.Background(), bytes.NewReader(w.log.Bytes()), int64(w.log.Len())+1); !errors.Is(err, errChanged) {
		t.Fatalf("got %v", err)
	}
}

func TestReadingChangesNothing(t *testing.T) {
	w := noisy(t)
	w.save()
	list := func() (out []string) {
		_ = filepath.Walk(w.home, func(p string, fi os.FileInfo, err error) error {
			out = append(out, fmt.Sprint(p, fi.Size(), fi.Mode(), fi.ModTime()))
			return err
		})
		return out
	}
	before := list()
	w.grantRead()
	if !slices.Equal(before, list()) {
		t.Fatal("the read changed the home folder")
	}
}

func (w *world) grantRead() {
	if _, err := Read(context.Background(), w.grant, Checkpoint{}, since, until); err != nil {
		w.t.Fatal(err)
	}
}

func TestGrantJSON(t *testing.T) {
	data, _ := json.Marshal(Grant{"p", "c", "t", "h"})
	if string(data) != `{"path":"p","checkout":"c","thread":"t","host":"h"}` {
		t.Fatalf("got %s", data)
	}
}

func TestUndatedGapsAreToldFromCountedOnes(t *testing.T) {
	for _, c := range []struct {
		reasons []string
		want    bool
	}{
		{nil, false},
		{[]string{gapLimit}, false},
		{[]string{gapContext, gapRewound, gapClash, gapLimit}, false},
		{[]string{gapGrew}, true},
		{[]string{gapLimit, gapTail}, true},
		{[]string{gapMessage}, true},
	} {
		s := newScan(Grant{}, since, until)
		s.lost(c.reasons...)
		if got := s.result().Undated(); got != c.want {
			t.Errorf("%q: %t", c.reasons, got)
		}
	}
	if !(Result{Partial: true}).Undated() {
		t.Error("a gap without a reason is not known to be counted")
	}
}
