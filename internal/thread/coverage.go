package thread

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/checkoutsource"
)

// What was read of each source, and what is known to be missing.

// unread says that the last try gave nothing, or that a source cannot be used now.
func (g *pager) unread(s *Source) bool {
	return s.Problem != "" || g.trouble[s.ID] != "" || s.Good.IsZero()
}

// lacking says that something which could matter now is known to be missing.
func (s *Source) lacking() bool { return s.Partial || s.Missing.UserNewer || s.Missing.LeadNewer }

// gap says in a few words what of a source is not here, and in fewer for a narrow
// button. Both are empty if nothing is known to be missing. It gives a reason only
// if the read gave one. All of it stands under “What was read”.
func (g *pager) gap(s *Source) (text, short string) {
	talk, m := s.Kind == conversation, s.Missing
	switch {
	case talk && s.Lost:
		return "conversation replaced, so not read", "Chat not read"
	case talk && g.unread(s):
		return "conversation not read", "Chat not read"
	case g.unread(s):
		return s.Label + " folder not read", "Folder unread"
	case !talk || m.User+m.Lead == 0:
		return s.partly()
	}
	which, how := "some messages", "filtered out" // on purpose, if nothing else went wrong
	if m.UserNewer {
		which = "newest user message"
	} else if m.LeadNewer {
		which = "newest final answer"
	} else if s.Partial {
		return s.partly()
	}
	if s.Partial {
		how = "left out"
	}
	return which + " " + how, "Chat gaps"
}

const onlyPart = "Only part of the conversation was read."

// partly is that for a source which was read, but not in full. The reasons are the
// fixed sentences of the readers. More than one, or another, is not guessed at.
func (s *Source) partly() (text, short string) {
	if !s.Partial {
		return "", ""
	}
	note := func(start string) (string, bool) {
		for _, n := range s.Notes {
			if rest, ok := strings.CutPrefix(n, start); ok {
				return strings.TrimSpace(rest), true
			}
		}
		return "", false
	}
	if s.Kind == conversation {
		why, _ := note(onlyPart)
		return cmp.Or(map[string]string{
			"Only the latest messages were kept.":                                            "older messages omitted",
			"The conversation grew while it was read.":                                       "conversation grew during the check",
			"The conversation was rolled back, so messages before that point were left out.": "messages before a rollback omitted",
			"The folder of a turn could not be checked, so its messages were left out.":      "messages from an unchecked folder omitted",
		}[why], "some messages may be missing"), "Chat gaps"
	}
	if why, ok := note("Status board:"); ok {
		if strings.Contains(why, "format problem") {
			return "board not used, format problem", "Board unread"
		}
		return "board not readable", "Board unread"
	}
	for _, start := range []string{"Report", "Recorded answers"} {
		if _, ok := note(start); ok {
			return "some reports or answers not used", "Report gaps"
		}
	}
	if s.Kind == deckReports {
		return "some reports may be missing", "Report gaps"
	}
	if _, ok := note(checkoutsource.FromGit); ok {
		return "some commits not read", "Commit gaps"
	}
	return "some entries may be missing", "Board gaps"
}

func (g *pager) source(s *Source) ReadView {
	v := ReadView{Label: s.Label}
	why := cmp.Or(g.trouble[s.ID], s.Problem)
	switch {
	case why != "" && s.Good.IsZero():
		v.State, v.Bad = "never read. "+why, true
	case why != "":
		v.State, v.Bad = "last read "+g.stamp(s.Good)+". "+why, true
	case s.Good.IsZero():
		v.State, v.Bad = "not read yet", true
	case s.Kind == deckReports:
		v.State = "read " + g.stamp(s.Good)
	case s.Kind == conversation:
		v.State = "read " + g.stamp(s.Good)
		if m := s.Missing; m.UserNewer {
			v.State += ". A later user message (" + g.stamp(m.LastUser) + ") was left out"
		} else if m.LeadNewer {
			v.State += ". A later final answer (" + g.stamp(m.LastLead) + ") was left out"
		}
	default:
		parts := []string{"no usable board"}
		if day, err := time.Parse(time.DateOnly, s.Board); err == nil {
			parts[0] = "board of " + day.Format("Jan 2")
		}
		if s.Git.Known {
			n := plural(s.Git.Commits, "commit", "commits") + " in 7 days"
			if s.Git.Partial {
				n = "at least " + n
			}
			if s.Git.Since > 0 {
				n += fmt.Sprintf(", %d since the check before", s.Git.Since)
			}
			parts = append(parts, n)
		}
		v.State = strings.Join(parts, ", ")
	}
	if s.Partial && !v.Bad {
		why, _ := s.partly()
		v.State += ". " + upper(why)
	}
	v.Notes = append([]string{}, s.Notes...)
	left := func(n int, one, many, why string) {
		if n > 0 {
			v.Notes = append(v.Notes, plural(n, one, many)+why)
		}
	}
	m := s.Missing
	left(m.User, "user message was", "user messages were", " left out whole, the latest from "+g.stamp(m.LastUser)+".")
	left(m.Lead, "final answer of the lead was", "final answers of the lead were", " left out whole, the latest from "+g.stamp(m.LastLead)+".")
	if m.User+m.Lead > 0 {
		v.Notes = append(v.Notes, "That happens with quotes, code, images, paths, text that may be sensitive, a handoff from another session, or a turn that did not run in this checkout.")
	}
	left(s.Skipped, "statement was", "statements were", " left out on purpose, such as a quote, code or text that may be sensitive.")
	left(m.Progress, "progress note", "progress notes", " of the lead passed over, as always.")
	return v
}

// ---- times ----

func (g *pager) stamp(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	if t = t.In(g.loc); t.Format(time.DateOnly) == g.now.Format(time.DateOnly) {
		return t.Format("3:04 PM")
	}
	return t.Format("Jan 2, 3:04 PM")
}

func (g *pager) due(r *Record) string {
	if r.DueDay {
		return "on " + r.Due.In(g.loc).Format("Jan 2")
	}
	return "at " + g.stamp(r.Due)
}
