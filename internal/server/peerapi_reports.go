package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/notify"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
	"github.com/TaylorFinklea/harness-deck/internal/store"
)

type peerQuestion struct {
	ID      string   `json:"id"`
	Prompt  string   `json:"prompt"`
	Mode    string   `json:"mode"`
	Options []string `json:"options"`
}

func peerQuestionFor(b manifest.Block) (peerQuestion, bool) {
	q := peerQuestion{ID: manifest.InteractiveID(b), Prompt: manifest.BlockPrompt(b)}
	if q.ID == "" {
		return q, false
	}
	switch body := b.Body.(type) {
	case *manifest.AskBlock:
		q.Mode = body.ResolvedMode()
		switch q.Mode {
		case "choice", "multi":
			q.Options = body.Options
		case "yesno":
			q.Options = []string{"yes", "no"}
		case "text":
			return q, true
		default:
			return q, false
		}
	case *manifest.DecisionBlock:
		q.Mode, q.Options = "decision", []string{body.A.Tag, body.B.Tag}
	case *manifest.ApprovalBlock:
		q.Mode, q.Options = "approval", []string{manifest.ApprovalApproved, manifest.ApprovalChangesRequested}
	}
	seen := make(map[string]bool)
	for _, opt := range q.Options {
		if strings.TrimSpace(opt) == "" || seen[opt] {
			return q, false
		}
		seen[opt] = true
	}
	return q, len(q.Options) > 0
}

// Keep decision tags attached to their titles and tradeoffs. BlockText
// alone is a search index and omits these, tables and quantitative panels.
func peerReportText(rep *manifest.Report, answers respond.File) (string, []peerQuestion) {
	var text strings.Builder
	var questions []peerQuestion
	sides := func(a, b manifest.CompareSide) {
		for _, side := range []manifest.CompareSide{a, b} {
			fmt.Fprintf(&text, "%s — %s\n", side.Tag, side.Title)
			for _, item := range side.Items {
				fmt.Fprintf(&text, "- %s %s\n", item.Kind, item.Text)
			}
		}
	}
	bars := func(rows []manifest.Bar) {
		for _, row := range rows {
			fmt.Fprintf(&text, "%s %g%%\n", row.Label, row.Pct)
		}
	}
	if rep.Verdict != "" {
		fmt.Fprintln(&text, rep.Verdict)
	}
	for _, b := range rep.Blocks {
		text.WriteByte('\n')
		if b.Body != nil && b.Body.PanelTitle() != "" {
			fmt.Fprintln(&text, b.Body.PanelTitle())
		}
		if b.Body != nil && manifest.InteractiveTypes[b.Type] {
			for _, p := range b.Body.PanelPills() { // part of what is asked
				fmt.Fprintln(&text, p.Text)
			}
		}
		switch body := b.Body.(type) {
		case *manifest.DecisionBlock:
			fmt.Fprintln(&text, body.Prompt)
			sides(body.A, body.B)
		case *manifest.CompareBlock:
			sides(body.A, body.B)
		case *manifest.TableBlock:
			fmt.Fprintln(&text, strings.Join(body.Columns, " | "))
			for _, row := range body.Rows {
				fmt.Fprintln(&text, strings.Join(row, " | "))
			}
		case *manifest.MetricsBlock:
			for _, m := range body.Metrics {
				fmt.Fprintf(&text, "%s %s%s %s\n", m.Label, m.Value, m.Unit, m.Delta)
			}
			bars(body.Bars)
		case *manifest.BarchartBlock:
			bars(body.Bars)
		case *manifest.RisksBlock:
			for _, risk := range body.Risks {
				fmt.Fprintf(&text, "%s %s %g%%\n", risk.Severity, risk.Label, risk.Pct)
			}
			for _, c := range body.Callouts {
				fmt.Fprintln(&text, c.Markdown)
			}
		case *manifest.DiffBlock:
			for _, file := range body.Files {
				for _, line := range file.Lines {
					fmt.Fprintln(&text, line.Kind, line.Text)
				}
			}
		case *manifest.HTMLBlock, nil:
			fmt.Fprintln(&text, "[Block available on the host dashboard]")
		default:
			text.WriteString(manifest.BlockText(&manifest.Report{Blocks: []manifest.Block{b}}))
		}
		if q, ok := peerQuestionFor(b); ok {
			answer, standing, answered := answers.For(rep, b)
			open := answers.Open(rep, b)
			if answered {
				label := "Answered —"
				switch {
				case open:
					label = "Earlier answer —"
				case standing == respond.NotKnown:
					label = "An answer —"
				}
				fmt.Fprintln(&text, label, answer.Value)
				if answer.Note != "" {
					fmt.Fprintln(&text, answer.Note)
				}
			}
			switch was, _ := answer.Question(); standing {
			case respond.OtherWords:
				fmt.Fprintf(&text, "It was given to other words:\n%s\n", manifest.QuestionText(was))
			case respond.NotKnown:
				if _, err := manifest.Question(rep, manifest.InteractiveID(b)); err == manifest.ErrSharedID {
					fmt.Fprintln(&text, "Two questions share its id, so it is not known which one this was given to.")
				} else {
					fmt.Fprintln(&text, "It is not known what this was given to.")
				}
			}
			if _, err := manifest.Question(rep, q.ID); open && err == nil { // no answer to a shared id is taken
				questions = append(questions, q)
			}
		}
	}
	return strings.TrimSpace(text.String()), questions
}

func peerReportVersion(hostID string, e store.Entry, rep *manifest.Report, answers respond.File) string {
	// A replaced manifest can leave a previous run's answers beside it.
	// Don't disclose those answers or merge a new response into that file.
	if (answers.Project != "" && answers.Project != e.Project) || (answers.Run != "" && answers.Run != e.Run) {
		return ""
	}
	// The name changes whenever a phone is shown more of a question than before, so that an
	// open page from then has to be loaded again.
	return peerVersion(hostID, "report with pills", e.Project, e.Run, e.Dir, rep, answers)
}

var errPeerAnswer = errors.New("invalid answer")

func checkPeerAnswer(rep *manifest.Report, answers respond.File, answer respond.Response) error {
	// Parse is intentionally lenient. Never accept ambiguous block IDs,
	// unknown modes or a values array on a single-answer question.
	match, err := manifest.Question(rep, answer.Block)
	if _, exists := answers.Responses[answer.Block]; exists && (err != nil || !answers.Open(rep, match)) {
		return errPeerStale
	}
	if err != nil {
		return errPeerAnswer
	}
	q, ok := peerQuestionFor(match)
	if !ok || (q.Mode == "multi") != (len(answer.Values) > 0) {
		return errPeerAnswer
	}
	seen := make(map[string]bool)
	for _, v := range answer.Values {
		if seen[v] {
			return errPeerAnswer
		}
		seen[v] = true
	}
	if manifest.CheckAnswer(rep, answer.Block, answer.Value, answer.Values) != nil {
		return errPeerAnswer
	}
	return nil
}

func (s *Server) peerReport(w http.ResponseWriter, r *http.Request, hostID string) {
	project, run := r.PathValue("project"), r.PathValue("run")
	rep, entry, err := s.store.Get(project, run)
	if err != nil {
		http.Error(w, "report not found", http.StatusNotFound)
		return
	}
	if rep.Archived || rep.Project != project || rep.ID != run {
		http.Error(w, errPeerStale.Error(), http.StatusConflict)
		return
	}
	if r.Method != http.MethodPost {
		var answers respond.File
		if entry.ArchifyRoot == "" {
			answers, err = respond.Load(entry.Dir)
			if err != nil {
				http.Error(w, "answers unavailable", http.StatusInternalServerError)
				return
			}
		}
		version := peerReportVersion(hostID, entry, rep, answers)
		if version == "" {
			http.Error(w, errPeerStale.Error(), http.StatusConflict)
			return
		}
		body, questions := peerReportText(rep, answers)
		writeJSONStatus(w, http.StatusOK, map[string]any{
			"host_id": hostID, "version": version,
			"title": rep.Title, "text": body, "questions": questions,
		})
		return
	}
	if entry.ArchifyRoot != "" {
		http.Error(w, "saved visuals are read-only", http.StatusConflict)
		return
	}
	// The version names every word that the phone was shown, so no other proof is needed. An
	// older host refuses a field that it does not know.
	var req struct {
		peerPrecondition
		Block  string   `json:"block"`
		Value  string   `json:"value"`
		Values []string `json:"values"`
		Note   string   `json:"note"`
	}
	if !readPeerWrite(w, r, hostID, &req, &req.peerPrecondition) {
		return
	}
	answer := respond.Response{Block: req.Block, Value: req.Value, Values: req.Values, Note: req.Note}
	if len(req.Values) > 0 {
		answer.Value = strings.Join(req.Values, ", ")
	}
	if req.Block == "" || strings.ContainsRune(req.Block+answer.Value+req.Note, '\x00') {
		http.Error(w, errPeerAnswer.Error(), http.StatusBadRequest)
		return
	}
	// Re-read under the writer locks. A successful write always adds an
	// answer, permanently invalidating this version.
	_, err = respond.RecordIf(entry.Dir, project, run, answer, func(current respond.File) (manifest.Block, error) {
		now, e, err := s.store.Get(project, run)
		if err != nil || e.Dir != entry.Dir || e.ArchifyRoot != "" || now.Archived ||
			now.Project != project || now.ID != run || peerReportVersion(hostID, e, now, current) != req.Version {
			return manifest.Block{}, errPeerStale
		}
		if err := checkPeerAnswer(now, current, answer); err != nil {
			return manifest.Block{}, err
		}
		return manifest.Question(now, answer.Block)
	})
	switch err {
	case errPeerStale:
		http.Error(w, err.Error(), http.StatusConflict)
	case errPeerAnswer:
		http.Error(w, err.Error(), http.StatusBadRequest)
	case nil:
		s.answerRecorded(entry, answer)
		writeJSONStatus(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		http.Error(w, "could not record answer", http.StatusInternalServerError)
	}
}

// Local and peer responses have identical effects after a successful write.
func (s *Server) answerRecorded(e store.Entry, answer respond.Response) {
	s.store.ScanProjects(s.projects.Enabled())
	s.hub.broadcast("reports")
	data, _ := json.Marshal(map[string]string{
		"project": e.Project, "run": e.Run, "block": answer.Block, "value": answer.Value,
	})
	s.hub.broadcastEvent("response", string(data))
	go func() {
		if err := notify.Run(s.cfg.NotifyCommand, e.Dir, e.Project, e.Run, answer.Block, answer.Value, answer.Note); err != nil {
			log.Print("harness-deck: notify command failed")
		}
	}()
}
