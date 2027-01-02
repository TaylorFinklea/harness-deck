package server

import (
	"slices"
	"strings"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
	"github.com/TaylorFinklea/harness-deck/internal/store"
)

func criticalOpen(a alerts.Alert) bool {
	return a.Schema == alerts.Schema && a.State == alerts.StateOpen && a.Severity == alerts.SeverityCritical && alerts.SafeName(a.Project) && alerts.SafeName(a.ID)
}

func alertTarget(a alerts.Alert) nativeTarget {
	return nativeTarget{Kind: "alert", Project: a.Project, ID: a.ID}
}

// Both the live peer inbox and the watcher use the exact same projection.
// Skip ambiguous, stale or unreadable questions even if the index counted them.
func reportTargets(e store.Entry, rep *manifest.Report, answers respond.File) []nativeTarget {
	if rep.Archived || rep.Status != "awaiting-review" || rep.Project != e.Project || rep.ID != e.Run ||
		(answers.Project != "" && answers.Project != e.Project) || (answers.Run != "" && answers.Run != e.Run) {
		return nil
	}
	counts := make(map[string]int)
	for _, b := range rep.Blocks {
		counts[manifest.InteractiveID(b)]++
	}
	var out []nativeTarget
	for _, b := range rep.Blocks {
		if b.Type != "decision" && b.Type != "approval" {
			continue
		}
		q, ok := peerQuestionFor(b)
		if !ok || !answers.Open(rep, b) || counts[q.ID] != 1 {
			continue
		}
		out = append(out, nativeTarget{Kind: "report", Project: e.Project, ID: e.Run, Block: q.ID, source: e.Dir, again: askedAgain(answers, b)})
	}
	return out
}

// askedAgain names the words of a question that is open although it has an answer, and when
// that was given.
func askedAgain(answers respond.File, b manifest.Block) string {
	answer, answered := answers.Responses[manifest.InteractiveID(b)]
	if !answered {
		return ""
	}
	return answer.At + " " + manifest.Asked(b)
}

// openAtStart says if Deck started while the answers could not be read, and t was open then with
// the words that it has now. A question that nobody answered is not news for new words.
func openAtStart(known map[nativeTarget]bool, t nativeTarget) bool {
	for k := range known {
		asked, was := strings.CutPrefix(k.again, unread)
		if k.again = t.again; was && k == t && (t.again == "" || strings.HasSuffix(t.again, asked)) {
			return true
		}
	}
	return false
}

func (s *Server) liveReportTargets(project, run string) []nativeTarget {
	rep, entry, err := s.store.Get(project, run)
	if err != nil || rep == nil {
		return nil
	}
	answers, err := respond.Load(entry.Dir)
	if err != nil {
		return nil
	}
	return reportTargets(entry, rep, answers)
}

func (s *Server) stillOpen(t nativeTarget) bool {
	if t.Kind == "report" {
		return slices.Contains(s.liveReportTargets(t.Project, t.ID), t)
	}
	a, err := s.alerts.Get(t.Project, t.ID)
	return err == nil && criticalOpen(a) && alertTarget(a) == t
}
