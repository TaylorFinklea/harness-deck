// Package threadsource reads the recent messages of one Codex conversation that
// its owner enrolled. It opens exactly the file the grant names, never lists or
// looks for another one, writes nothing, runs nothing and sends nothing.
//
// It supports one confirmed form: an interactive CLI conversation with paginated
// history from Codex 0.178 to 0.180. Anything else is refused.
//
// What it returns is for private review. The text rules in text.go leave out
// what looks like code, quotes, relayed instructions, secrets or personal data.
// They are patterns, so they can miss some and do not make a text safe to share.
package threadsource

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Grant is the owner's permission to read one conversation. Every field has to
// match what the reader finds.
type Grant struct {
	Path     string `json:"path"`     // absolute, physical path of the standard rollout file
	Checkout string `json:"checkout"` // absolute, physical path of the folder it ran in
	Thread   string `json:"thread"`
	Host     string `json:"host"`
}

// Item is one message. The role "user" only names the channel it came in on. It
// does not prove who wrote it, and nothing in a message is an authorization.
type Item struct {
	ID   string // the same for the same message on every read, and says nothing about it
	Role string // "user" or "lead"
	Text string
	At   time.Time // UTC, when Codex says the message was complete
}

// Result is one bounded read, oldest message first.
//
// Every skipped message is counted once more by what it was: Skipped is the sum
// of Commentary, WithheldUser and WithheldLead. A withheld message can change
// what an earlier one means. If LastWithheldUser is after the latest item of the
// user, that item may be out of date.
type Result struct {
	Items   []Item
	Skipped int    // messages in the window that were found and left out, commentary included
	Partial bool   // something in the window may be missing without being counted
	Reason  string // why, in fixed sentences without any content

	Commentary       int       // progress notes of the lead, which are never returned
	WithheldUser     int       // left out for any reason, such as privacy, folder, identity or limit
	WithheldLead     int       // the same for final answers, and for messages of an unknown phase
	LastWithheldUser time.Time // UTC, zero if there is none
	LastWithheldLead time.Time

	Next Checkpoint // for the read after this one
}

// Checkpoint says which file was read and how far. Codex only appends, so a later
// read has to find that very file with those very bytes at its start. It holds no
// text, and it is no part of the grant, because its owner never writes one. The
// zero value stands for a conversation that was not read before.
type Checkpoint struct {
	Inode uint64 `json:"inode"` // without the device, whose number can change with a restart
	Size  int64  `json:"size"`  // up to the end of the last complete record
	Sum   string `json:"sum"`   // SHA-256 of that much
}

// ErrReplaced means that the file is not the one a checkpoint is from, or lost
// something it had. What was read before can then neither be confirmed nor
// corrected, so nothing of the file is returned.
var ErrReplaced = errors.New("the conversation is not a continuation of what was read before")

// Undated reports whether something may be missing without a count and a time
// here. It could be newer than any message, and change what that means.
func (r Result) Undated() bool {
	rest := r.Reason
	for _, counted := range []string{gapContext, gapRewound, gapClash, gapLimit} {
		rest = strings.ReplaceAll(rest, counted, "")
	}
	return r.Partial && (r.Reason == "" || strings.TrimSpace(rest) != "")
}

const (
	maxFile    = 256 << 20
	maxRecord  = 32 << 20 // a longer record is passed over and reported
	maxRecords = 500_000
	maxItems   = 120
	maxHeld    = 8 << 20 // of candidate messages, more than maxItems of the longest
	maxTime    = time.Minute
	maxID      = 200
)

// Errors are fixed sentences. The cause is dropped because a system error can
// contain a path.
var (
	errWindow   = errors.New("the time window is not valid")
	errGrant    = errors.New("the grant is not valid on this machine")
	errHost     = errors.New("the grant names another host than this machine has now, so the conversation must be enrolled again")
	errUnsafe   = errors.New("the conversation file or a folder above it is missing or not safe to read")
	errCheckout = errors.New("the checkout is not one real folder of this user")
	errTooLarge = errors.New("the conversation is too large to read")
	errRead     = errors.New("the conversation could not be read")
	errChanged  = errors.New("the conversation was replaced or rewritten while it was read")
	errMetadata = errors.New("the conversation does not start with valid metadata")
	ErrForm     = errors.New("the conversation is not in the supported form")
	errIdentity = errors.New("the conversation does not match the grant")
)

// Reasons for a partial result.
const (
	gapInvalid = "A record could not be read."
	gapLarge   = "A record was too large to read."
	gapKind    = "A record was of an unknown kind."
	gapMessage = "A message had no usable identity, time or content."
	gapContext = "The folder of a turn could not be checked, so its messages were left out."
	gapOrder   = "Record numbers were missing."
	gapTail    = "The last record was incomplete."
	gapGrew    = "The conversation grew while it was read."
	gapRewound = "The conversation was rolled back, so messages before that point were left out."
	gapClash   = "Different messages had the same identity and were left out."
	gapLimit   = "Only the latest messages were kept."
)

// Read returns the messages completed from since up to, but not including,
// until. From is the checkpoint of the last read that was used. On an error the
// result is empty.
func Read(ctx context.Context, g Grant, from Checkpoint, since, until time.Time) (Result, error) {
	return read(ctx, g, from, since, until, func() {})
}

// read calls scanned between the scan and the final checks, for the tests.
func read(ctx context.Context, g Grant, from Checkpoint, since, until time.Time, scanned func()) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, maxTime)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if since.IsZero() || !since.Before(until) {
		return Result{}, errWindow
	}
	home, parts, err := g.locate()
	if err != nil {
		return Result{}, err
	}
	checkout, err := realFolder(g.Checkout)
	if err != nil {
		return Result{}, errCheckout
	}
	f, before, err := open(home, parts)
	if err != nil {
		return Result{}, err
	}
	defer f.Close()
	if err := from.check(ctx, f, before); err != nil {
		return Result{}, err
	}
	size := before.Size()
	if size > maxFile {
		return Result{}, errTooLarge
	}
	s, whole := newScan(g, since, until), sha256.New()
	if err := s.file(ctx, io.TeeReader(io.NewSectionReader(f, 0, size), whole), size); err != nil {
		return Result{}, err
	}
	scanned()

	// The same file must still be there, with the start that the checkpoint knows
	// and exactly the bytes that were scanned.
	again, after, err := open(home, parts)
	if err != nil {
		return Result{}, errChanged
	}
	defer again.Close()
	if err := from.check(ctx, again, after); err != nil {
		return Result{}, err
	}
	if !os.SameFile(before, after) || after.Size() < size || after.Size() == size && !after.ModTime().Equal(before.ModTime()) {
		return Result{}, errChanged
	}
	sums, err := prefixes(ctx, again, from.Size, s.end, size)
	switch {
	case ctx.Err() != nil:
		return Result{}, ctx.Err()
	case err != nil || sums[2] != hex.EncodeToString(whole.Sum(nil)):
		return Result{}, errChanged
	case from != Checkpoint{} && sums[0] != from.Sum:
		return Result{}, ErrReplaced
	}
	if now, err := realFolder(g.Checkout); err != nil || !os.SameFile(checkout, now) {
		return Result{}, errCheckout
	}
	if after.Size() > size {
		s.lost(gapGrew)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	out := s.result()
	out.Next = Checkpoint{Inode: inode(after), Size: s.end, Sum: sums[1]}
	return out, nil
}

// check wants the file of the checkpoint, with the same bytes at its start.
func (c Checkpoint) check(ctx context.Context, f io.ReaderAt, fi os.FileInfo) error {
	if c == (Checkpoint{}) {
		return nil
	}
	if c.Size <= 0 || c.Size > maxFile || c.Inode != inode(fi) || fi.Size() < c.Size {
		return ErrReplaced
	}
	sums, err := prefixes(ctx, f, c.Size)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err == io.EOF: // it was cut in this moment
		return ErrReplaced
	case err != nil:
		return errRead
	case sums[0] != c.Sum:
		return ErrReplaced
	}
	return nil
}

// prefixes returns the digest of each of these lengths, in one pass. They must
// not decrease.
func prefixes(ctx context.Context, f io.ReaderAt, lengths ...int64) (sums []string, err error) {
	h, at := sha256.New(), int64(0)
	for _, n := range lengths {
		if _, err := io.CopyN(h, contextReader{ctx, io.NewSectionReader(f, at, n-at)}, n-at); err != nil {
			return nil, err
		}
		at = n
		sums = append(sums, hex.EncodeToString(h.Sum(nil)))
	}
	return sums, nil
}

// record is one line. Only what is named here and below is ever decoded.
type record struct {
	Timestamp string
	Ordinal   *int64
	Type      string
	Payload   json.RawMessage
}

type message struct {
	ID      string
	Phase   string
	Content []struct {
		Type, Text   string
		TextElements []json.RawMessage `json:"text_elements"`
	}
}

type kept struct {
	Item
	turn string
}

type scan struct {
	g            Grant
	since, until time.Time
	out          Result              // what was left out so far
	kept         []kept              // candidates, because a later record can still exclude them
	held         int                 // about how many bytes they take
	seen         map[string][32]byte // what each message in the window said, by evidence ID
	clash        map[string]bool     // evidence IDs with more than one meaning
	here         map[string]bool     // turns that ran in the checkout, since the last rollback
	elsewhere    map[string]bool     // turns that ran in another folder
	unclear      map[string]bool     // turns with a folder that could not be read
	last         *int64              // the latest record number
	end          int64               // where the last complete record ends
	waiting      []string            // gaps that may still turn out to be before the window
	entered      bool                // a record was not from before the window
	reasons      []string
}

func newScan(g Grant, since, until time.Time) *scan {
	return &scan{g: g, since: since, until: until, seen: map[string][32]byte{}, clash: map[string]bool{},
		here: map[string]bool{}, elsewhere: map[string]bool{}, unclear: map[string]bool{}}
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// file goes through the records once and holds one of them at a time.
func (s *scan) file(ctx context.Context, src io.Reader, size int64) error {
	r := bufio.NewReaderSize(contextReader{ctx, src}, 64<<10)
	var line []byte
	var total int64
	for n := 0; ; {
		line = line[:0]
		length := 0
		var err error
		for {
			var part []byte
			part, err = r.ReadSlice('\n')
			if length += len(part); length <= maxRecord {
				line = append(line, part...)
			}
			if err != bufio.ErrBufferFull {
				break
			}
		}
		total += int64(length)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err == io.EOF && total != size:
			return errChanged
		case err != nil && err != io.EOF:
			return errRead
		case err == io.EOF && n == 0:
			return errMetadata
		case err == io.EOF:
			if length > 0 { // Codex ends every record with a new line
				s.gap(gapTail)
			}
			return nil
		}
		s.end = total
		if n++; n > maxRecords {
			return errTooLarge
		}
		if length > maxRecord {
			if n == 1 {
				return errMetadata
			}
			s.gap(gapLarge)
			continue
		}
		if err := s.record(line, n == 1); err != nil {
			return err
		}
	}
}

func (s *scan) record(line []byte, first bool) error {
	var r record
	bad := json.Unmarshal(line, &r) != nil || r.Type == ""
	if first && (bad || r.Type != "session_meta") {
		return errMetadata
	}
	at, err := time.Parse(time.RFC3339Nano, r.Timestamp)
	if bad {
		s.gap(gapInvalid)
		if r.Type == "" { // only its time can be used
			if err == nil {
				s.settle(at)
			}
			return nil
		}
		r.Ordinal = nil // go on, because it may still tell a folder or a thread
	}
	if r.Ordinal != nil {
		if s.last != nil && *r.Ordinal <= *s.last {
			s.rewind()
		} else if s.last != nil && *r.Ordinal > *s.last+1 {
			s.gap(gapOrder)
		}
		s.last = r.Ordinal
	}
	if err == nil {
		s.settle(at)
	}
	switch r.Type {
	case "session_meta":
		return s.metadata(r.Payload)
	case "turn_context":
		return s.context(r.Payload, bad)
	case "event_msg":
		var e struct{ Type string }
		switch {
		case json.Unmarshal(r.Payload, &e) != nil || e.Type == "":
			s.gap(gapInvalid)
		case e.Type == "thread_rolled_back":
			s.rewind()
		case e.Type == "item_completed":
			return s.item(r, at)
		}
	// These repeat messages, or hold instructions, tool data, summaries and token counts.
	case "response_item", "compacted", "world_state", "inter_agent_communication", "inter_agent_communication_metadata", "token_usage_record":
	default:
		s.gap(gapKind)
	}
	return nil
}

// Versions names for people what versions accepts.
const Versions = "0.178 to 0.180"

var versions = regexp.MustCompile(`^0\.(?:178|179|180)\.\d+$`)

// metadata holds for every such record, because a fork carries the metadata of
// the conversation it came from.
func (s *scan) metadata(payload []byte) error {
	var m struct {
		ID, Cwd      string
		SessionID    *string `json:"session_id"`
		Version      string  `json:"cli_version"`
		HistoryMode  string  `json:"history_mode"`
		Source       any
		ThreadSource any `json:"thread_source"`
		ForkedFrom   any `json:"forked_from_id"`
		Parent       any `json:"parent_thread_id"`
		Base         any `json:"history_base"`
	}
	if json.Unmarshal(payload, &m) != nil {
		return errMetadata
	}
	if m.ID != s.g.Thread || m.SessionID != nil && *m.SessionID != s.g.Thread || !samePath(m.Cwd, s.g.Checkout) {
		return errIdentity
	}
	if m.Source != "cli" || m.ThreadSource != nil && m.ThreadSource != "user" || m.HistoryMode != "paginated" ||
		m.ForkedFrom != nil || m.Parent != nil || m.Base != nil || !versions.MatchString(m.Version) {
		return ErrForm
	}
	return nil
}

// context notes where a turn ran. Only a valid record of the checkout lets the
// messages of its turn be returned, and a later one does not undo another folder
// or an unusable one. Without a turn there is no telling which messages it is
// about. The record around it can be damaged, and then it only counts against.
func (s *scan) context(payload []byte, damaged bool) error {
	var t struct {
		TurnID string `json:"turn_id"`
		Cwd    string
	}
	bad := json.Unmarshal(payload, &t) != nil
	switch {
	case t.TurnID == "" || len(t.TurnID) > maxID:
		return errIdentity
	case bad || t.Cwd == "":
		s.unclear[t.TurnID] = true
		s.gap(gapContext)
	case !samePath(t.Cwd, s.g.Checkout):
		s.elsewhere[t.TurnID] = true
	case !damaged:
		s.here[t.TurnID] = true
	}
	return nil
}

// samePath compares a recorded folder, which can be a path or a file URL.
func samePath(recorded, want string) bool {
	if u, err := url.Parse(recorded); err == nil && u.Scheme == "file" && u.Host == "" {
		recorded = u.Path
	}
	return recorded == want
}

func (s *scan) item(r record, written time.Time) error {
	var e struct {
		ThreadID    string `json:"thread_id"`
		TurnID      string `json:"turn_id"`
		CompletedAt int64  `json:"completed_at_ms"`
		Item        json.RawMessage
	}
	bad := json.Unmarshal(r.Payload, &e) != nil
	if e.ThreadID != "" && e.ThreadID != s.g.Thread { // whatever the item is
		return errIdentity
	}
	at := written
	if e.CompletedAt > 0 {
		at = time.UnixMilli(e.CompletedAt).UTC()
	}
	s.entered = s.entered || !at.Before(s.since) // the record itself can have no time
	var kind struct{ Type string }
	if json.Unmarshal(e.Item, &kind) != nil || kind.Type == "" {
		s.gap(gapInvalid)
		return nil
	}
	role := map[string]string{"UserMessage": "user", "AgentMessage": "lead"}[kind.Type]
	if role == "" {
		if bad {
			s.gap(gapInvalid)
		}
		return nil
	}
	var m message
	bad = json.Unmarshal(e.Item, &m) != nil || bad
	if role == "lead" && m.Phase == "commentary" {
		role = "commentary"
	}
	if bad || r.Ordinal == nil || e.ThreadID == "" || e.CompletedAt <= 0 || len(m.Content) == 0 ||
		m.ID == "" || len(m.ID) > maxID || e.TurnID == "" || len(e.TurnID) > maxID {
		s.gap(gapMessage)
		if s.within(at) {
			s.withhold(role, at)
		}
		return nil
	}
	if !s.within(at) {
		return nil
	}
	name, _ := json.Marshal([]string{s.g.Thread, e.TurnID, m.ID})
	hash := sha256.Sum256(name)
	id := "ev-" + hex.EncodeToString(hash[:16])
	said := sha256.Sum256(bytes.Join([][]byte{[]byte(at.Format(time.RFC3339Nano)), e.Item}, []byte{0}))
	if old, ok := s.seen[id]; ok {
		if old != said {
			s.clash[id] = true
			s.withhold(role, at)
			s.lost(gapClash)
		}
		return nil
	}
	s.seen[id] = said
	text, ok := m.text(role)
	if !ok {
		s.withhold(role, at)
		return nil
	}
	s.keep(kept{Item{ID: id, Role: role, Text: text, At: at}, e.TurnID})
	return nil
}

// withhold counts a message that is left out, without anything it said.
func (s *scan) withhold(role string, at time.Time) {
	s.out.Skipped++
	n, last := &s.out.WithheldUser, &s.out.LastWithheldUser
	switch role {
	case "commentary":
		s.out.Commentary++
		return
	case "lead":
		n, last = &s.out.WithheldLead, &s.out.LastWithheldLead
	}
	*n++
	if at.After(*last) {
		*last = at.UTC()
	}
}

// text returns the words of a message if all of it may be returned. A message
// with an attachment or a marked part, such as pasted text, is left out whole,
// because its words alone could mean something else.
func (m message) text(role string) (string, bool) {
	want := "text"
	if role != "user" {
		if want = "Text"; m.Phase != "final_answer" {
			return "", false
		}
	}
	var parts []string
	for _, c := range m.Content {
		if c.Type != want || len(c.TextElements) > 0 {
			return "", false
		}
		parts = append(parts, c.Text)
	}
	return prose(strings.Join(parts, "\n"))
}

func (s *scan) within(t time.Time) bool { return !t.Before(s.since) && t.Before(s.until) }

// gap notes something that could not be read and has no time of its own. It is
// dropped if the next record with a time is still from before the window, unless
// an earlier one was not, because then only the clock went back.
func (s *scan) gap(reason string) { s.waiting = append(s.waiting, reason) }

func (s *scan) settle(at time.Time) {
	s.entered = s.entered || !at.Before(s.since)
	if s.entered {
		s.lost(s.waiting...)
	}
	s.waiting = s.waiting[:0]
}

func (s *scan) lost(reasons ...string) {
	for _, r := range reasons {
		if !slices.Contains(s.reasons, r) {
			s.reasons = append(s.reasons, r)
		}
	}
}

// rewind drops what came before a rollback. How far it went is not known for
// certain, and a withdrawn message must not look current.
func (s *scan) rewind() {
	if len(s.kept) > 0 {
		s.drop(len(s.kept))
		s.lost(gapRewound)
	}
	clear(s.seen) // the same message may be written again
	clear(s.clash)
	clear(s.here) // a context may be withdrawn too, so a turn needs a new one
}

// size is what a candidate takes, with a generous share for its other fields.
func (k kept) size() int { return len(k.Text) + len(k.turn) + 256 }

// keep holds a message until all records are known, or until there are too many.
func (s *scan) keep(k kept) {
	s.kept = append(s.kept, k)
	if s.held += k.size(); s.held <= maxHeld {
		return
	}
	s.exclude(false)
	s.sort()
	n := 0
	for held := s.held; held > maxHeld/2; n++ {
		held -= s.kept[n].size()
	}
	s.limit(n)
}

func (s *scan) sort() {
	slices.SortStableFunc(s.kept, func(a, b kept) int { return a.At.Compare(b.At) })
}

// limit drops the oldest candidates.
func (s *scan) limit(n int) {
	if n > 0 {
		s.drop(n)
		s.lost(gapLimit)
	}
}

func (s *scan) drop(n int) {
	for _, k := range s.kept[:n] {
		s.held -= k.size()
		s.withhold(k.Role, k.At)
	}
	s.kept = slices.Delete(s.kept, 0, n)
}

// exclude removes the candidates that are known not to belong here. At the end
// it also removes those of a turn without a context, which could still follow
// until then.
func (s *scan) exclude(end bool) {
	s.kept = slices.DeleteFunc(s.kept, func(k kept) bool {
		unchecked := s.unclear[k.turn] || end && !s.here[k.turn] && !s.elsewhere[k.turn]
		if !unchecked && !s.clash[k.ID] && !s.elsewhere[k.turn] {
			return false
		}
		if unchecked {
			s.lost(gapContext)
		}
		s.held -= k.size()
		s.withhold(k.Role, k.At)
		return true
	})
}

func (s *scan) result() Result {
	s.lost(s.waiting...)
	s.exclude(true)
	s.sort()
	s.limit(len(s.kept) - maxItems)
	out := s.out
	out.Partial, out.Reason = len(s.reasons) > 0, strings.Join(s.reasons, " ")
	for _, k := range s.kept {
		out.Items = append(out.Items, k.Item)
	}
	return out
}
