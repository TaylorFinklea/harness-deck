// Package checkoutsource reads what one enrolled checkout says about itself: its
// status board, the reports kept in it with their recorded answers, and that its
// local Git history moved. It opens only files below the folder it is given, follows
// no link there, writes nothing and never runs Git.
//
// A claim found in a source stays a claim, and a missing source stays a gap.
package checkoutsource

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
	"github.com/TaylorFinklea/harness-deck/internal/status"
)

// Interval is what the reader looks at. Until is exclusive, and no later than now.
type Interval struct{ From, Until time.Time }

// Gap is one input that was not fully read.
type Gap struct {
	Source string
	State  State
	Detail string
}

// The names of what is read, as a Gap gives them.
const (
	FromDeck    = "Reports in Deck's own folder"
	FromBoard   = "Status board"
	FromReports = "Report saved in this checkout"
	FromAnswers = "Recorded answers"
	FromDates   = "Report dates"
	FromGit     = "Local Git history"
)

// Facts is everything that was read, without any arrangement.
type Facts struct {
	Activity       Activity
	Board          Board
	Reports        []Report // newest first
	Gaps           []Gap
	NoReportFolder bool // looked for in the checkout, and not there
	dir            os.FileInfo
}

// Is reports whether this was read from this very folder.
func (f *Facts) Is(dir os.FileInfo) bool { return f.dir != nil && os.SameFile(f.dir, dir) }

// Board is one read of the project's STATUS.md.
type Board struct {
	State                 State
	AsOf                  string
	Lanes                 []Lane
	NeedsYou, NotVerified []Line
	Delivered             []Delivery
}

type Lane struct {
	Name  string
	Cards []Card
}

type Card struct {
	State string
	Title Line
	Lines []Line // its items, and then its note
}

type Delivery struct {
	Date string
	Line Line
}

// Line is one line of a board, ready for display. Key is made of the line as it was
// written and says nothing itself, so two lines that differ only in a path or an address
// stay two.
type Line struct{ Text, Key string }

// Report is one report file and the answers beside it.
type Report struct {
	File, Project, Run     string // its place below .harness, and what it says itself, for matching only and never shown
	Title, Status, Verdict string
	Created                time.Time // as the source states it; zero if unusable
	Written                time.Time // when its file was last written, at most the time of this check
	Archived               bool
	Questions              []Question
	Drift                  []string // why the report itself flags possible drift
	Answered               []Given  // what its own answers file has an answer for, also if it has no such question
	AnswersRead            bool     // and that is all there is
	Unresolved             string   // why nothing can be concluded from it
	Foreign                bool     // not provably this project's, so none of its words are kept
	Cut                    bool     // it has more questions than were read
	unresolvedState        State
	answersState           State
	elsewhere              bool     // it was read whole, and names one other project
	ids                    []string // raw distinct run ids it could claim here, for matching only
}

const (
	// AfterCheck is why an answer that came while a check was running is not used yet.
	AfterCheck = "The recorded answer is dated after this check, so check again."
	// SharedID is why no answer can count for a question, whatever it is.
	SharedID = "Two questions in this report share one id."
)

// Given is an answer that Deck has, for matching only. Asked is the Asked of the question
// that it was given to, or empty if Deck did not keep those words. Doubt says that it may have
// been given to an earlier question, or to another one with the same id.
type Given struct {
	ID, Asked string
	Doubt     bool
}

// QuestionState says what is known about one interactive block.
type QuestionState string

const (
	Pending  QuestionState = "pending"
	Answered QuestionState = "answered"
	Unknown  QuestionState = "unknown"
	Inactive QuestionState = "inactive" // the report is not awaiting review
)

type Question struct {
	Kind, Prompt string
	ID           string // exactly as the report has it, for matching only and never shown
	Section      int    // its place in the report, from 1
	Asked        string // names the question with all it says, see manifest.Asked
	Former       string // and how that was named until 2026, from the raw text
	State        QuestionState
	Why          string // for Unknown
	Filed        bool   // Deck has an answer under its id, whatever that is worth
	Worded       bool   // and kept its words, which are the same
	Open         bool   // Deck asks it, also if it has an answer
	// Answer is matched by question id, and it is for these words only if Worded says so.
	Answer     string
	Noted      bool      // a note qualifies the answer, so Answer is left out
	AnsweredAt time.Time // as the source states it
}

// unrecognized stands in for a status, severity or state outside the known
// set. The raw value could be any text, so it is never kept.
const unrecognized = "not recognized"

func recognized(value string, ok bool) string {
	if ok {
		return value
	}
	return unrecognized
}

type collector struct {
	reader
	Interval
	paths []*regexp.Regexp // input paths, removed from any displayed text
}

// Input selects either a checkout excluding Deck's folder or one named folder
// inside it. Want pins the directory before any file is read.
type Input struct {
	Deck    bool
	Exclude []string // current and previously agreed Deck roots
	Want    os.FileInfo
	opened  func(string) // tests count all file opens
}

// Collect reads a checkout with no separate Deck folder.
func Collect(ctx context.Context, path string, in Interval) (Facts, error) {
	return (Input{}).Collect(ctx, path, in)
}

// Collect reads one folder once. It fails only if the folder cannot be opened at
// all. Every later problem becomes a Gap.
func (input Input) Collect(ctx context.Context, path string, in Interval) (Facts, error) {
	if strings.TrimSpace(path) == "" { // filepath.Abs turns a blank into the current folder
		return Facts{}, errors.New("the path is blank")
	}
	if !in.From.Before(in.Until) {
		return Facts{}, errors.New("the interval must end after it starts")
	}
	c := &collector{reader: reader{ctx: ctx, opened: input.opened, left: maxTotalBytes, entries: maxEntries, items: maxItems}, Interval: in}
	root, resolved, err := OpenDir(path)
	if err != nil {
		return Facts{}, err
	}
	defer root.Close()
	abs, _ := filepath.Abs(path)
	for _, p := range []string{resolved, abs} {
		if len(p) > 1 {
			c.paths = append(c.paths, regexp.MustCompile(regexp.QuoteMeta(p)+`[^\s"']*`))
		}
	}
	var f Facts
	if f.dir, err = root.Stat("."); err != nil {
		return Facts{}, err
	}
	if input.Want != nil && (!f.Is(input.Want) || resolved != path) {
		return Facts{}, errors.New("the folder changed")
	}
	var absent []string
	for _, path := range input.Exclude {
		info, err := os.Stat(path)
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			absent = append(absent, path)
			continue
		}
		if err != nil {
			return Facts{}, err
		}
		c.exclude = append(c.exclude, info)
	}
	if input.Deck { // it is inside one of them, and another one can be inside it
		if c.excluded(f.dir) {
			return Facts{}, errors.New("the folder is now Deck's whole report folder")
		}
		c.reports(root, filepath.Base(resolved), &f, true)
		return f, came(absent)
	}
	if len(c.exclude) > 0 {
		for d := resolved; ; d = filepath.Dir(d) {
			info, err := os.Stat(d)
			if err != nil || c.excluded(info) {
				return Facts{}, errors.New("the checkout may be inside Deck's report folder")
			}
			if d == filepath.Dir(d) {
				break
			}
		}
	}
	c.board(root, &f)
	c.reports(root, filepath.Base(resolved), &f, false)
	act, gaps := c.activity(root)
	f.Activity, f.Gaps = act, append(f.Gaps, gaps...)
	return f, came(absent)
}

// came says if a folder that is not to be read was made during the read, which may have met it.
func came(absent []string) error {
	for _, path := range absent {
		if _, err := os.Stat(path); err == nil {
			return errors.New("Deck's report folder was made during the read")
		}
	}
	return nil
}

func (c *collector) board(root *os.Root, p *Facts) {
	gap := func(st State, detail string) {
		p.Board.State = st
		p.Gaps = append(p.Gaps, Gap{FromBoard, st, detail})
	}
	dir, st := c.dir(root, ".docs", "ai")
	if st != Read {
		gap(st, "No readable STATUS.md.")
		return
	}
	defer dir.Close()
	data, st := c.file(dir, status.FileName, status.MaxBytes)
	if st != Read {
		gap(st, "No readable STATUS.md.")
		return
	}
	board, problems := status.Parse(data)
	if len(problems) > 0 {
		gap(Invalid, plural(len(problems), "format problem", "format problems")+", first on line "+fmt.Sprint(problems[0].Line)+". Nothing on it is used.")
		return
	}
	out := Board{State: Read, AsOf: board.AsOf, NeedsYou: c.lines(board.NeedsYou), NotVerified: c.lines(board.NotVerified)}
	for _, lane := range board.Lanes {
		l := Lane{Name: c.clean(lane.Name, 120)}
		for _, card := range lane.Cards {
			lines := card.Items
			if card.Note != "" {
				lines = append(slices.Clone(lines), card.Note)
			}
			l.Cards = append(l.Cards, Card{card.State, c.line(card.Title), c.lines(lines)})
		}
		out.Lanes = append(out.Lanes, l)
	}
	for _, d := range board.Delivered {
		out.Delivered = append(out.Delivered, Delivery{d.Date, c.line(d.Text)})
	}
	p.Board = out
}

func (c *collector) line(s string) Line {
	return Line{c.clean(s, 120), fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(strings.Fields(s), " "))))}
}

func (c *collector) lines(list []string) (out []Line) {
	for _, s := range list {
		out = append(out, c.line(s))
	}
	return out
}

func (c *collector) reports(root *os.Root, name string, p *Facts, deck bool) {
	gap := func(source string, st State, detail string) { p.Gaps = append(p.Gaps, Gap{source, st, detail}) }
	dir, source, order := root, FromDeck, "newest file first"
	if !deck {
		var st State
		dir, st = c.dir(root, ".harness")
		switch st {
		case Read:
			defer dir.Close()
		case Absent, skipped:
			p.NoReportFolder = true
			return
		default:
			gap(FromReports, st, "The project's report folder was not read.")
			return
		}
		source, order = FromReports, "last run name first"
	}
	bad := map[State]int{}
	count := 0
	visit := func(run *os.Root, file string, answers State) bool {
		if count++; count > maxReportsPerDir || !c.take() {
			return false
		}
		if r, st := c.report(run, answers, name); st == Read {
			r.File = file
			p.Reports = append(p.Reports, r)
		} else {
			bad[st]++
		}
		return true
	}
	complete := false
	if deck {
		complete = c.newest(dir, bad, visit)
	} else {
		complete = c.walkReports(dir, nil, bad, visit)
	}
	if !complete {
		gap(source, Truncated, fmt.Sprintf("Not every report was read. At most %d are, %s.", maxReportsPerDir, order))
	}
	// Absent here means it was listed and then gone, not that there was none.
	for _, st := range []State{Absent, Invalid, Unreadable, Unsupported, Refused, Truncated} {
		if n := bad[st]; n > 0 {
			gap(source, st, plural(n, "report or folder was", "reports or folders were")+" not used.")
		}
	}
	// The dashboard shows one of two reports that claim the same run. Here
	// neither can be trusted to be the live question, so neither wins. Another
	// project's report has no ids here: its run is not one of this project's.
	runs := map[string]int{}
	for _, r := range p.Reports {
		for _, id := range r.ids {
			runs[id]++
		}
	}
	for i := range p.Reports {
		r := &p.Reports[i]
		if r.Unresolved != "" {
			continue
		}
		if n := runs[r.ids[0]]; n > 1 { // a resolved report has exactly one
			r.fail(Ambiguous, fmt.Sprintf("%d report files claim this same run.", n))
		}
	}
	undated, foreign, elsewhere := 0, 0, 0
	for _, r := range p.Reports {
		switch {
		case deck && r.elsewhere:
			elsewhere++
		case deck && r.Foreign:
			foreign++
		case r.Unresolved != "": // even if it says archived, that is not reliable
			gap(source, r.unresolvedState, r.Unresolved)
		case r.answersState != Read:
			gap(FromAnswers, r.answersState, "Answers beside a report could not be matched to its questions.")
		case r.has(Unknown):
			gap(FromAnswers, Ambiguous, "A question or its recorded answer could not be read reliably.")
		}
		if r.Cut {
			gap(source, Truncated, "A report has more questions than were read.")
		}
		if !r.Foreign && (r.Created.IsZero() || r.Created.After(c.Until)) {
			undated++
		}
	}
	if foreign > 0 {
		gap(source, Ambiguous, plural(foreign, "report was not used, because its project name is", "reports were not used, because their project name is")+" missing or unclear.")
	}
	if elsewhere > 0 {
		gap(source, Elsewhere, plural(elsewhere, "report was not used, because it names", "reports were not used, because they name")+" another project.")
	}
	if undated > 0 {
		gap(FromDates, Ambiguous, plural(undated, "report has", "reports have")+" no usable date.")
	}
	slices.SortStableFunc(p.Reports, func(a, b Report) int { return b.Created.Compare(a.Created) })
}

// Run names in Deck's folder need not be dates. Look at file dates first,
// then open only the newest reports, walking each path without links again.
func (c *collector) newest(root *os.Root, bad map[State]int, visit func(*os.Root, string, State) bool) bool {
	type candidate struct {
		file    string
		answers State
		when    time.Time
	}
	var list []candidate
	all := c.walkReports(root, nil, bad, func(dir *os.Root, file string, answers State) bool {
		if fi, err := dir.Lstat("report.json"); err != nil {
			bad[failure(err)]++
		} else if !plain(fi) {
			bad[Refused]++
		} else {
			list = append(list, candidate{file, answers, fi.ModTime()})
		}
		return true
	})
	slices.SortStableFunc(list, func(a, b candidate) int { return b.when.Compare(a.when) })
	for i, x := range list {
		if i >= maxReportsPerDir || c.expired() {
			return false
		}
		parts := strings.Split(x.file, "/")
		dir, st := c.dir(root, parts[:len(parts)-1]...)
		if st != Read {
			bad[st]++
			continue
		}
		more := visit(dir, x.file, x.answers)
		if dir != root {
			dir.Close()
		}
		if !more {
			return false
		}
	}
	return all
}

// walkReports visits report folders in descending name order, because a run
// is usually named for its UTC time. It returns false once visit does. at is where
// dir is below the first one. visit also gets the state a missing answers file would have: Read if the listing
// proves there was none, Absent if it was listed, and otherwise why the listing
// cannot tell.
func (c *collector) walkReports(dir *os.Root, at []string, bad map[State]int, visit func(dir *os.Root, file string, answers State) bool) bool {
	entries, st := c.list(dir, maxDirEntries)
	if st != Read {
		bad[st]++
	}
	answers := st
	if slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == respond.FileName }) {
		answers = Absent
	}
	for _, e := range slices.Backward(entries) {
		switch {
		case c.expired():
			return false
		case e.Name() == "report.json":
			if !visit(dir, path.Join(path.Join(at...), e.Name()), answers) {
				return false
			}
		case e.Name() == ".git" || e.Name() == "node_modules":
		case e.Type()&os.ModeSymlink != 0:
			bad[Refused]++
		case e.IsDir() && len(at) >= maxReportDepth:
			bad[Truncated]++
		case e.IsDir():
			sub, st := c.dir(dir, e.Name())
			if st == skipped {
				continue
			}
			if st != Read {
				bad[st]++
				continue
			}
			more := c.walkReports(sub, append(at, e.Name()), bad, visit)
			sub.Close()
			if !more {
				return false
			}
		}
	}
	return true
}

func (r *Report) fail(st State, why string) {
	r.unresolvedState, r.Unresolved = st, why
	for i := range r.Questions {
		r.Questions[i].State, r.Questions[i].Why = Unknown, why
		r.Questions[i].Answer, r.Questions[i].Noted, r.Questions[i].AnsweredAt = "", false, time.Time{}
	}
}

func (r Report) has(st QuestionState) bool {
	return slices.ContainsFunc(r.Questions, func(q Question) bool { return q.State == st })
}

// report reads one manifest and its answers from the same pinned directory.
// missing is what it means if the answers file is not there; see walkReports.
func (c *collector) report(dir *os.Root, missing State, project string) (Report, State) {
	data, st := c.file(dir, "report.json", maxReportBytes)
	if st != Read {
		return Report{}, st
	}
	// Settle whose report this is before keeping any of its words. Decoding
	// keeps the last of a repeated field, which proves nothing, so look at every
	// project and run the file names. If one project is this one, it may well be
	// a second file for any of those runs.
	foreign := Report{Title: "A report not matched to this project", Foreign: true}
	if json.Valid(data) && repeatsKey(data) {
		if slices.Contains(topStrings(data, "project"), project) {
			foreign.ids = topStrings(data, "id")
		}
		foreign.fail(Ambiguous, "The report file repeats a field or could not be fully checked.")
		return foreign, Read
	}
	rep, err := manifest.Parse(data)
	switch {
	case err != nil:
		return Report{}, Invalid
	case rep.Schema != manifest.Schema:
		return Report{}, Unsupported
	case rep.Project != project:
		foreign.fail(Ambiguous, "The report names a different project than the one it was found under.")
		foreign.elsewhere = rep.Project != ""
		return foreign, Read
	}
	r := Report{
		ids: []string{rep.ID}, Project: rep.Project, Run: rep.ID, Title: c.clean(rep.Title, 160), Written: c.Until,
		Status: recognized(rep.Status, manifest.ValidStatus(rep.Status)), Verdict: c.clean(rep.Verdict, 280),
		Archived: rep.Archived, Drift: c.drift(rep),
	}
	if r.Title == "" {
		r.Title = "Untitled report"
	}
	r.Created, _ = time.Parse(time.RFC3339, rep.Created)
	answers, st, why := c.answers(dir, missing, rep)
	r.answersState = st
	// Looked up after the file was read, so this is never earlier than what was read.
	if info, err := dir.Lstat("report.json"); err == nil {
		if answers.Written = info.ModTime(); answers.Written.Before(c.Until) {
			r.Written = answers.Written
		}
	}
	waiting := !rep.Archived && rep.Status == "awaiting-review"
	ids := map[string]int{}
	for _, b := range rep.Blocks {
		ids[manifest.InteractiveID(b)]++
	}
	// A key and the question its answer names must agree. If not, neither
	// question can be called answered or waiting.
	conflict := map[string]bool{}
	for id, a := range answers.Responses {
		if a.Block != id {
			conflict[id], conflict[a.Block] = true, true
		}
	}
	for n, b := range rep.Blocks {
		if !manifest.InteractiveTypes[b.Type] {
			continue
		}
		if len(r.Questions) >= maxQuestions || !c.take() {
			r.Cut = true
			break
		}
		q := c.question(b)
		q.Section = n + 1
		id := manifest.InteractiveID(b)
		answer, standing, found := answers.For(rep, b)
		_, known := answer.Question()
		q.Filed, q.Worded, q.Open = found, known && standing == respond.Counts, waiting && answers.Open(rep, b)
		switch {
		case b.Body == nil || id == "":
			q.State, q.Why = Unknown, "The question itself could not be read."
		case ids[id] > 1:
			q.State, q.Why = Unknown, SharedID
		case !answerable(b):
			q.State, q.Why = Unknown, "The options offered are blank or repeated."
		case st != Read:
			q.State, q.Why = Unknown, why
		case conflict[id]:
			q.State, q.Why = Unknown, "A recorded answer is filed under one question and names another."
		case standing == respond.OtherWords && waiting:
			q.State = Pending
		case standing == respond.OtherWords:
			q.State = Inactive
		case found && manifest.CheckAnswer(rep, id, answer.Value, answer.Values) != nil:
			q.State, q.Why = Unknown, "The recorded answer is not one this question offers."
		case found:
			if q.AnsweredAt, q.Why = c.answeredAt(rep, answers, answer, q.Worded); q.Why != "" {
				q.State, q.AnsweredAt = Unknown, time.Time{}
				break
			}
			if standing != respond.Counts { // as Deck sees it, which asks once more
				q.State, q.Why, q.AnsweredAt = Unknown, "The report was written after this answer, so it may belong to an earlier question.", time.Time{}
				break
			}
			q.State, q.Noted = Answered, strings.TrimSpace(answer.Note) != ""
			// An ask can hold free text the owner wrote, and a note can change
			// what an answer means. Say only that they exist.
			if b.Type != manifest.TypeAsk && !q.Noted {
				q.Answer = c.clean(answer.Value, 160)
			}
		case !waiting:
			q.State = Inactive
		default:
			q.State = Pending
		}
		r.Questions = append(r.Questions, q)
	}
	if st == Read {
		for id, a := range answers.Responses {
			if id == "" || ids[id] == 0 {
				r.answersState = Ambiguous // an answer to a question that is gone
			}
			if !conflict[id] {
				given := Given{ID: id, Doubt: ids[id] > 1}
				if was, known := a.Question(); known {
					given.Asked = manifest.Asked(was)
				} else if !given.Doubt {
					given.Doubt = waiting && answers.Since(rep, a)
				}
				r.Answered = append(r.Answered, given)
			}
		}
		slices.SortFunc(r.Answered, func(a, b Given) int { return strings.Compare(a.ID, b.ID) })
		r.AnswersRead = len(conflict) == 0
	}
	switch {
	case rep.ID == "":
		r.fail(Invalid, "The report has no run id.")
	case !manifest.ValidStatus(rep.Status):
		r.fail(Invalid, "The report's status is not one Deck knows.")
	}
	return r, Read
}

// answers reads responses.json and trusts it only if it is whole and names
// this exact report. Having no such file is Read with no answers, but only if
// missing says so. why explains any other state.
func (c *collector) answers(dir *os.Root, missing State, rep *manifest.Report) (f respond.File, st State, why string) {
	data, st := c.file(dir, respond.FileName, maxAnswerBytes)
	switch {
	case st == Absent && missing == Read:
		return f, Read, ""
	case st == Absent && missing == Absent:
		return f, Absent, "The answers file was there and then gone before it was read."
	case st == Absent:
		return f, missing, "The report's folder was not listed in full, so an answers file may have been missed."
	case st != Read:
		return f, st, "The answers file was not read."
	}
	if err := json.Unmarshal(data, &f); err != nil || f.Responses == nil {
		return f, Invalid, "The answers file is corrupt or incomplete."
	}
	switch {
	case repeatsKey(data):
		st, why = Ambiguous, "The answers file repeats a field or could not be fully checked."
	case f.Version != 0 && f.Version != 1: // files from before the field have none
		st, why = Unsupported, "The answers file uses a version this build does not read."
	case f.Elsewhere(rep.Project, rep.ID):
		return respond.File{}, Ambiguous, "The answers file belongs to a different report." // Deck asks anew
	default:
		return f, Read, ""
	}
	return f, st, why // Deck shows such answers, so they are there, whatever they are worth
}

// answeredAt dates an answer, or says why its dates cannot be trusted. An
// answer older than its report was given to some earlier version of it, which
// does not matter if it is worded: Deck kept its words, and they are the same.
func (c *collector) answeredAt(rep *manifest.Report, f respond.File, a respond.Response, worded bool) (time.Time, string) {
	at, err := time.Parse(time.RFC3339, a.At)
	if err != nil {
		return at, "The recorded answer has no readable time."
	}
	created, err := time.Parse(time.RFC3339, rep.Created)
	if err != nil && !worded {
		return at, "The report has no readable time, so its recorded answer cannot be placed."
	}
	updated, err := time.Parse(time.RFC3339, f.Updated)
	switch {
	case at.Before(created) && !worded:
		return at, "The recorded answer is older than this report, so it may belong to an earlier question."
	case at.After(c.Until):
		return at, AfterCheck
	case f.Updated != "" && (err != nil || updated.Before(at)):
		return at, "The answers file and its answer give conflicting times."
	}
	return at, ""
}

// answerable mirrors the rule the live inbox uses: every offered option has to
// be present and distinct, or an answer could not be told apart.
func answerable(b manifest.Block) bool {
	var options []string
	switch body := b.Body.(type) {
	case *manifest.ApprovalBlock:
		return true
	case *manifest.DecisionBlock:
		options = []string{body.A.Tag, body.B.Tag}
	case *manifest.AskBlock:
		switch body.ResolvedMode() {
		case "text", "yesno":
			return true
		case "choice", "multi":
			options = body.Options
		}
	}
	seen := map[string]bool{}
	for _, o := range options {
		if strings.TrimSpace(o) == "" || seen[o] {
			return false
		}
		seen[o] = true
	}
	return len(options) > 0
}

func (c *collector) question(b manifest.Block) Question {
	q := Question{Asked: manifest.Asked(b), Former: manifest.Asked(manifest.Block{Raw: b.Raw}), Kind: b.Type, ID: manifest.InteractiveID(b), Prompt: c.clean(manifest.BlockPrompt(b), 280)}
	if q.Prompt == "" && b.Body != nil {
		q.Prompt = "Untitled question"
	}
	return q
}

// flagsDrift is the whole rule for what counts as a drift flag: a risks block
// that its author titled exactly this. Nothing is ever guessed from wording
// elsewhere, from Git, from a board's age or from a diagram.
func flagsDrift(title string) bool {
	t := strings.ToLower(strings.Join(strings.Fields(strings.TrimRight(strings.TrimSpace(title), "?:.")), " "))
	return t == "scope drift" || t == "possible drift"
}

// drift returns the reasons given under such a title. A low risk or a plain
// remark there does not flag anything, since it may say that all is well.
func (c *collector) drift(rep *manifest.Report) (why []string) {
	add := func(ok bool, text string) {
		if text = c.clean(text, 280); ok && text != "" && len(why) < maxDrift {
			why = append(why, text)
		}
	}
	for _, b := range rep.Blocks {
		body, ok := b.Body.(*manifest.RisksBlock)
		if !ok || !flagsDrift(body.Title) {
			continue
		}
		for _, r := range body.Risks {
			add(slices.Contains([]string{"med", "high", "crit"}, r.Severity), r.Label)
		}
		for _, call := range body.Callouts {
			add(call.Level == "warn" || call.Level == "err", call.Markdown)
		}
	}
	return why
}

var (
	pathText = regexp.MustCompile("(^|[\\s\"'`(\\[<=:,;])(?:(?:file://)?(?:~|/(?:Users|home|root|private|tmp|var|opt|etc|mnt|srv|Volumes))/|[A-Za-z]:\\\\)[^\\s\"'`)\\]>,;]*")
	mailText = regexp.MustCompile(`[\w.%+-]+@[\w-]+(?:\.[\w-]+)*\.[A-Za-z]{2,}`)
)

// clean prepares untrusted text for display: one line, no control or
// direction-changing characters, no machine paths or email addresses, and a
// length limit. It is best effort. A secret in plain words still shows, which
// is why the page is private.
func (c *collector) clean(s string, limit int) string {
	cut := len(s) > maxCleanBytes
	if cut { // at a space, so half a path or address is not left behind
		s = s[:maxCleanBytes]
		if i := strings.LastIndexAny(s, " \t\r\n"); i > 0 {
			s = s[:i]
		}
	}
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == utf8.RuneError:
			return -1
		}
		return r
	}, s)
	for _, p := range c.paths {
		s = p.ReplaceAllString(s, "[path]")
	}
	s = pathText.ReplaceAllString(s, "${1}[path]")
	s = mailText.ReplaceAllString(s, "[contact]")
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); cut || len(r) > limit {
		s = strings.TrimSpace(string(r[:min(len(r), limit-1)])) + "…"
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Clean prepares text from another source for display, by the same rules.
func Clean(s string, limit int) string { return (&collector{}).clean(s, limit) }
