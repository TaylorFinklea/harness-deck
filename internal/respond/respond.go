// Package respond manages responses.json — the file harness-deck writes into a
// run directory to record the user's answers, decisions, and approvals so the
// harness can pick them up on its next session.
package respond

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/jsonfile"
	"github.com/TaylorFinklea/harness-deck/internal/manifest"
)

// recordMu serializes Record's read-modify-write so two concurrent answers
// (phone + desktop, two tabs) can't load the same snapshot and erase each
// other. A single process-wide mutex is plenty: answers are human-paced.
var recordMu sync.Mutex

// FileName is the response file written alongside a report.json.
const FileName = "responses.json"

// responsesVersion is the current schema version stamped on File.Version.
const responsesVersion = 1

// maxPrior is the maximum number of superseded answers retained per block.
const maxPrior = 20

// maxPriorWords is the size of the file up to which superseded answers keep the words they
// were given to. Above it the oldest lose them first. The current answer always keeps them.
const maxPriorWords = 200 << 10

// PriorAnswer is one superseded answer, kept in Response.Prior (newest-first).
// It intentionally has no Prior field of its own — history entries never nest.
type PriorAnswer struct {
	Value  string   `json:"value"`
	Values []string `json:"values,omitempty"`
	Note   string   `json:"note,omitempty"`
	At     string   `json:"at"`
	// Asked is the question that this was given to, as Words gives it. Nil if it is not known.
	Asked json.RawMessage `json:"asked,omitempty"`
}

// Response is one recorded answer to an interactive block.
type Response struct {
	Block  string   `json:"block"`            // the interactive block's id
	Value  string   `json:"value"`            // chosen option / answer text / approval verdict; for multi, the joined selection
	Values []string `json:"values,omitempty"` // for mode=multi: the individual selected values
	Note   string   `json:"note,omitempty"`
	At     string   `json:"at"` // RFC3339 timestamp
	// Asked is the question that this was given to, as manifest.Words gives it. Older answers
	// have none, and an older Deck drops it when it writes the file.
	Asked json.RawMessage `json:"asked,omitempty"`
	Prior []PriorAnswer   `json:"prior,omitempty"` // superseded answers, newest-first, capped at maxPrior
}

// File is the on-disk responses.json for one run.
type File struct {
	Version   int                 `json:"version"`
	Run       string              `json:"run"`
	Project   string              `json:"project"`
	Updated   string              `json:"updated"`
	Responses map[string]Response `json:"responses"`
	// Written is when the report beside it was last written. Load sets it.
	Written time.Time `json:"-"`
}

// Standing says what an answer is worth for the words that its question has now.
type Standing string

const (
	Counts     Standing = "yes"
	OtherWords Standing = "other-words" // it was given to other words
	NotKnown   Standing = "not-known"   // its words were not kept, and the report was written since, or two questions share its id
	NotAsked   Standing = "not-asked"   // the report has no such question now
)

// For returns the answer that is filed for a question, and if it counts. Without the words
// that it was given to, it counts unless the report still waits and was written since.
func (f File) For(rep *manifest.Report, b manifest.Block) (Response, Standing, bool) {
	id := manifest.InteractiveID(b)
	r, found := f.Responses[id]
	if !found || id == "" {
		return Response{}, "", false
	}
	if _, err := manifest.Question(rep, id); err == manifest.ErrSharedID {
		return r, NotKnown, true
	}
	if was, known := r.Question(); known {
		if manifest.Asked(was) == manifest.Asked(b) {
			return r, Counts, true
		}
		return r, OtherWords, true
	}
	if f.Since(rep, r) {
		return r, NotKnown, true
	}
	return r, Counts, true
}

// Since says if the report still waits and was written after an answer. Without its words,
// such an answer may have been given to an earlier question.
func (f File) Since(rep *manifest.Report, r Response) bool {
	if rep.Status != waiting {
		return false
	}
	at, err := time.Parse(time.RFC3339, r.At)
	return err != nil || f.Written.IsZero() || f.Written.Truncate(time.Second).After(at)
}

// Open says if Deck should ask a question: nobody answered it, or its report still waits and
// the answer does not count. A finished report that is worded anew does not come back.
func (f File) Open(rep *manifest.Report, b manifest.Block) bool {
	_, standing, found := f.For(rep, b)
	return !found || rep.Status == waiting && standing != Counts
}

const waiting = "awaiting-review"

// Question is the question that this was given to, if its words were kept.
func (r Response) Question() (manifest.Block, bool) {
	var b manifest.Block
	if len(r.Asked) == 0 || json.Unmarshal(r.Asked, &b) != nil || manifest.InteractiveID(b) == "" {
		return manifest.Block{}, false
	}
	return b, true
}

// Load reads responses.json from a run directory. A missing file is not an
// error — it returns an empty File ready to record into.
func Load(dir string) (File, error) {
	f := File{Responses: map[string]Response{}}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return f, err
	}
	if f.Responses == nil {
		f.Responses = map[string]Response{}
	}
	if info, err := os.Stat(filepath.Join(dir, "report.json")); err == nil {
		f.Written = info.ModTime()
	}
	return f, nil
}

// RecordIf merges one response into a run directory's responses.json, creating
// the file if needed, and returns the updated File. The write is atomic
// (unique temp + rename) — this file holds the user's answers, the one
// artifact a crash mid-write must never truncate.
//
// The check runs under the same mutex as local answers and the lock used by
// report.json patches, so it can re-read the manifest and reject a stale
// snapshot. It returns the question that the answer is for, and its words are
// kept with the answer.
func RecordIf(dir, project, run string, r Response, check func(File) (manifest.Block, error)) (File, error) {
	unlock, err := jsonfile.Lock(filepath.Join(dir, "report.json.lock"))
	if err != nil {
		return File{}, err
	}
	defer unlock()
	recordMu.Lock()
	defer recordMu.Unlock()
	f, err := Load(dir)
	if err != nil {
		return f, err
	}
	question, err := check(f)
	if err != nil {
		return f, err
	}
	if r.Asked = manifest.Words(question); r.Asked == nil || manifest.InteractiveID(question) != r.Block {
		return f, errors.New("the question for this answer is not known")
	}
	if r.At == "" {
		r.At = time.Now().UTC().Format(time.RFC3339)
	}
	f.Run, f.Project, f.Updated = run, project, r.At

	// Build prior chain: prepend the old answer (if any) before overwriting.
	if old, ok := f.Responses[r.Block]; ok {
		r.Prior = append([]PriorAnswer{{Value: old.Value, Values: old.Values, Note: old.Note, At: old.At, Asked: old.Asked}}, old.Prior...)
		if len(r.Prior) > maxPrior {
			r.Prior = r.Prior[:maxPrior]
		}
	}

	f.Version = responsesVersion
	f.Responses[r.Block] = r

	data, err := f.fit()
	if err != nil {
		return f, err
	}
	return f, jsonfile.AtomicWrite(filepath.Join(dir, FileName), append(data, '\n'), 0o644)
}

// fit is the file as it is saved. Superseded answers can each repeat a long question, so the
// oldest go without once the file is too big.
func (f File) fit() ([]byte, error) {
	var old []*PriorAnswer
	for _, r := range f.Responses {
		for i := len(r.Prior) - 1; i >= 0; i-- { // from the oldest, also within one second
			if r.Prior[i].Asked != nil {
				old = append(old, &r.Prior[i])
			}
		}
	}
	slices.SortStableFunc(old, func(a, b *PriorAnswer) int { return strings.Compare(a.At, b.At) })
	for {
		data, err := json.MarshalIndent(f, "", "  ")
		if err != nil || len(data) <= maxPriorWords || len(old) == 0 {
			return data, err
		}
		for over := len(data) - maxPriorWords; over > 0 && len(old) > 0; old = old[1:] {
			over -= len(old[0].Asked)
			old[0].Asked = nil
		}
	}
}
