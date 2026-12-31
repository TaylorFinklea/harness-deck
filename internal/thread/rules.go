package thread

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/checkoutsource"
)

// The wording rules are few and fixed. They choose what to show, and never
// decide that something was approved or finished. What fits no rule stays a
// plain recent message.

const (
	maxText      = 240
	maxQuote     = 1000 // of the words of one sentence
	maxNearby    = 2000 // bytes of the other sentences of one message
	maxSentences = 400  // of one message, which has 16 KiB at most
	maxFromTalk  = 60   // records that a rule chose, newest first
	maxSaid      = 40   // other recent messages
	maxOfOne     = 5    // records from one message, so a long one cannot crowd out the rest
	longMessage  = 1500
)

var (
	sentenceEnd = regexp.MustCompile(`([.!?])\s+|\n+`)
	bullet      = regexp.MustCompile("^(?:(?:[-*#•]+|\\d+[.)])\\s+)+")
	fence       = regexp.MustCompile("^(?:`{3,}|~{3,})")
	leadIn      = `(?i)^(?:(?:ok|okay|yes|no|please|but|and|also|so|then),? )*`

	holds    = regexp.MustCompile(leadIn + `((?:don'?t|do not|never|hold|pause|stop|wait|leave .+ alone|not (?:yet|now|today|tonight))\b.*)$`)
	notHolds = regexp.MustCompile(leadIn + `(?:(?:don'?t|do not) (?:forget|hesitate|worry|wait|hold|stop|pause)|stop (?:waiting|holding)|never ?mind)\b`)
	intends  = regexp.MustCompile(`(?i)\b(?:must|only|make sure|has to|have to|needs? to (?:be|stay)|keep (?:it|this|the)|instead of|rather than|i(?:'d| would)? (?:want|need|prefer)|priority|focus on|no more)\b`)
	reminds  = regexp.MustCompile(leadIn + `(?:(?:ask|remind|ping|tell) me|check (?:back|in)|come back|follow up|revisit)\b`)

	asksLead  = regexp.MustCompile(`(?i)^(?:please|i need you to|you need to|waiting for you to|needs you:|(?:can|could|would|will) you(?: please)?)\s+(.+?)[?.!]*$`)
	asksWant  = regexp.MustCompile(`(?i)^(?:do you want(?: me| us)? to|should (?:i|we)|shall (?:i|we)|may (?:i|we)|ok(?:ay)? to) (.+)\?$`)
	withdraws = regexp.MustCompile(`(?i)\b(?:no longer (?:needed|necessary|required|blocked|failing)|not needed any ?more|please ignore my (?:earlier|last)|i was wrong|correction:)`)
	problem   = regexp.MustCompile(`(?i)\b(?:blocked|stuck|failed|fails|failing|cannot continue|can'?t continue)\b`)
	outcome   = regexp.MustCompile(`(?i)\b(?:passed|passes|finished|completed|published|delivered|merged|deployed|shipped|verified|fixed|(?:is|are) (?:done|complete|ready|live|in place))\b`)
	hedge     = regexp.MustCompile(`(?i)\b(?:if|unless|when|once|until|before|whether|pending|assuming|not|never|no|none|nothing|without|zero|0|will|would|should|could|may|might|expect|plan|cannot|yet|nearly|almost|partly|(?:do|does|did|ca|wo|is|are|was|were|has|have|had|could|should|would)n'?t)\b|\?$`)

	// Only the first says that a request is over. The others correct something, and
	// can just as well say that it is still open.
	released  = regexp.MustCompile(`(?i)\b(?:(?:is|are) no longer (?:needed|necessary|required)|(?:is|are) not needed any ?more|please ignore my (?:earlier|last) (?:request|question))\b`)
	corrected = regexp.MustCompile(`(?i)\bcorrection:`)
	limits    = regexp.MustCompile(`(?i)\b(?:still|but|however|except|only|though|although|wrong|remains?)\b`)
	decides   = regexp.MustCompile(`(?i)^(?:approve|choose|decide|pick|select|confirm|agree|accept|should|shall|may|whether|which|who)\b|\?$`)

	// What can take a result back need not name its subject: “It is still locked.”
	disputes = regexp.MustCompile(`(?i)\b(?:not|never|no|none|nothing|without|cannot|neither|nor|again|actually|instead|\w+n['’]t)\b|(?:^|[.!?…] )(?:it|this|that|they|these|those)\b`)

	putOff     = regexp.MustCompile(`(?i)\b(?:not before|revisit|(?:ask|remind|ping|tell) me|(?:come|check) back|check in|follow up|defer(?:red)?)\b`)
	planned    = regexp.MustCompile(`(?i)\b(?:not before|revisit|(?:ask|remind) me)\b`)
	notBefore  = regexp.MustCompile(`(?i)\bnot before\b`)
	laterBy    = regexp.MustCompile(`(?i)\b(?:after|from|revisit|again|come back|check back|until|not before|deferred|defer|remind)\b`)
	deadlineBy = regexp.MustCompile(`(?i)\b(?:due|deadline|by|before|closes|expires|no later than)\b`)
	clock12    = regexp.MustCompile(`(?i)\b(1[0-2]|0?[1-9])(?::([0-5]\d))?\s*([ap])\.?m\b`)
	clock24    = regexp.MustCompile(`\b([01]?\d|2[0-3]):([0-5]\d)\b`)
	isoDate    = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)
	monthDate  = regexp.MustCompile(`(?i)\b(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]* (\d{1,2})(?:st|nd|rd|th)?\b`)
	weekday    = regexp.MustCompile(`(?i)\b(monday|tuesday|wednesday|thursday|friday|saturday|sunday)\b`)
	nearDay    = regexp.MustCompile(`(?i)\b(today|tonight|tomorrow)\b`)
	inAWhile   = regexp.MustCompile(`(?i)\bin (\d{1,3}) (minute|hour|day)s?\b`)
	zone       = regexp.MustCompile(`\b(?:UTC|GMT|BST|CES?T|[ECMP][SD]?T)\b`)

	secretWord = regexp.MustCompile(`(?i)\b(?:passwords?|passwd|passphrase|secret|api[ _-]?keys?|access[ _-]?keys?|private[ _-]?keys?|(?:access|auth|bearer|refresh)[ _-]?token|recovery code|one-time code|ssn|social security|credit card)\b`)
	secretForm = regexp.MustCompile(`(?i)\b(?:sk|pk|ghp|gho|xox[a-z]|akia|eyj)[-_a-z0-9]{12,}|-----BEGIN|\b[a-z0-9]+=[^\s]{8,}|\b\d(?:[ -]?\d){12,18}\b`)
	labels     = regexp.MustCompile(`"[^"]*"|“[^“”]*”`)
	document   = regexp.MustCompile(`^(?:[a-z]{1,14}/)*20\d\d-\d\d-\d\d(?:-[a-z]{1,14}){2,8}$`) // the name of a dated one
	longToken  = regexp.MustCompile(`[A-Za-z0-9+/_=-]{28,}`)
	link       = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S+`)

	// Words that one session passes to another are nobody's here.
	handoff = regexp.MustCompile(`(?i)\bhand[- ]?(?:off|over)\b[^.!?\n]{0,60}:|\bhand[- ]?(?:off|over) (?:from|by|note|prompt|packet|message)\b|^\W*(?:from |via )?(?:the )?conductor\b[^.!?\n]{0,40}:|\b(?:relayed|forwarded|pasted) (?:from|by)\b`)
	breakAt = regexp.MustCompile(`([.!?])\s+|\n+|\s*…\s*`)
)

const withheld = "Wording not shown, it may be sensitive"

// suspect reports text that could hold a credential. It is a filter for the
// common forms and no guarantee.
func suspect(s string) bool {
	if secretWord.MatchString(s) || secretForm.MatchString(s) {
		return true
	}
	return slices.ContainsFunc(longToken.FindAllString(s, -1), func(t string) bool {
		return !document.MatchString(t) && strings.ContainsAny(t, "0123456789") && strings.ContainsAny(strings.ToLower(t), "abcdefghijklmnopqrstuvwxyz")
	})
}

// tidy makes one line of source text fit to keep, or says that it is suspect.
func tidy(s string, limit int) (string, bool) {
	if suspect(link.ReplaceAllString(s, " ")) {
		return withheld, true
	}
	return checkoutsource.Clean(link.ReplaceAllString(s, "[link]"), limit), false
}

// about is stricter than a shared topic: two words, or all of them.
func about(a, b string) bool {
	n, same := shared(a, b)
	return same && a != withheld && b != withheld && (n > 1 || len(words(a)) == 1 && len(words(b)) == 1)
}

var states = regexp.MustCompile(`(?i)\b(?:still|again|back|(?:once|twice)\b|(?:\d+|two|three|several|many) times|since\b.*|because\b.*|as of\b.*)`)

// contradicts reports whether a failure is about the same thing as earlier words.
// How each of them says that it works or not is no part of the thing, so “the garden
// pump is stuck” speaks against “the garden pump was fixed”, and what happened to
// the garden lamp, or to the manual of the pump, does not.
func contradicts(earlier, failure string) bool {
	thing := func(s string) string {
		for _, how := range []*regexp.Regexp{problem, outcome, states} {
			s = how.ReplaceAllString(s, " ")
		}
		return s
	}
	a, b := thing(earlier), thing(failure)
	n, _ := shared(a, b)
	return about(a, b) && 2*n > max(len(topic(a)), len(topic(b)))
}

var holdLimit = regexp.MustCompile(`(?i)[,;]|\b(?:until|before|after|unless|because|while|if|on|by|yet|for now)\b`)

// breaks reports whether something names the whole action that a hold is about.
// “Guided planting” does not break “don't publish the planting guide”.
func breaks(hold, text string) bool {
	if at := holdLimit.FindStringIndex(hold); at != nil {
		hold = hold[:at[0]]
	}
	want, got := words(hold), words(text)
	return len(want) > 1 && hold != withheld && !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(got, w) })
}

// dueIn finds the one moment a sentence names, in the time zone of said. More
// than one, another time zone or a missing anchor means none.
func dueIn(text string, said time.Time, loc *time.Location) (due time.Time, day bool) {
	if zone.MatchString(text) {
		return time.Time{}, false
	}
	if m := inAWhile.FindAllStringSubmatch(text, -1); len(m) == 1 && !said.IsZero() {
		n, _ := strconv.Atoi(m[0][1])
		unit := map[string]time.Duration{"minute": time.Minute, "hour": time.Hour, "day": 24 * time.Hour}[strings.ToLower(m[0][2])]
		return said.Add(time.Duration(n) * unit), false
	}
	said = said.In(loc)
	var dates []time.Time
	date := func(y int, m time.Month, d int) {
		if at := time.Date(y, m, d, 0, 0, 0, 0, loc); at.Day() == d && at.Month() == m {
			dates = append(dates, at)
		}
	}
	found := 0
	for _, s := range isoDate.FindAllString(text, -1) {
		found++
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			date(t.Year(), t.Month(), t.Day())
		}
	}
	rest := isoDate.ReplaceAllString(text, " ")
	if !said.IsZero() {
		for _, m := range monthDate.FindAllStringSubmatch(rest, -1) {
			found++
			t, _ := time.Parse("Jan", strings.ToUpper(m[1][:1])+strings.ToLower(m[1][1:3]))
			d, _ := strconv.Atoi(m[2])
			y := said.Year()
			if time.Date(y, t.Month(), d, 0, 0, 0, 0, loc).Before(said.AddDate(0, -6, 0)) {
				y++
			}
			date(y, t.Month(), d)
		}
		for _, m := range weekday.FindAllStringSubmatch(rest, -1) {
			found++
			for i := 1; i <= 7; i++ {
				if at := said.AddDate(0, 0, i); strings.EqualFold(at.Weekday().String(), m[1]) {
					date(at.Date())
				}
			}
		}
		for _, m := range nearDay.FindAllStringSubmatch(rest, -1) {
			found++
			at := said
			if strings.EqualFold(m[1], "tomorrow") {
				at = said.AddDate(0, 0, 1)
			}
			date(at.Date())
		}
	}
	if found > 1 || len(dates) != found {
		return time.Time{}, false
	}
	hour, minute, times := 0, 0, 0
	for _, m := range clock12.FindAllStringSubmatch(rest, -1) {
		times++
		hour, _ = strconv.Atoi(m[1])
		minute, _ = strconv.Atoi(m[2])
		if hour %= 12; strings.EqualFold(m[3], "p") {
			hour += 12
		}
	}
	for _, m := range clock24.FindAllStringSubmatch(clock12.ReplaceAllString(rest, " "), -1) {
		times++
		hour, _ = strconv.Atoi(m[1])
		minute, _ = strconv.Atoi(m[2])
	}
	switch {
	case times > 1, times == 0 && found == 0, found == 0 && said.IsZero():
		return time.Time{}, false
	case times == 0:
		return dates[0], true
	case found == 1:
		d := dates[0]
		return time.Date(d.Year(), d.Month(), d.Day(), hour, minute, 0, 0, loc), false
	}
	at := time.Date(said.Year(), said.Month(), said.Day(), hour, minute, 0, 0, loc)
	if at.Before(said) {
		at = at.AddDate(0, 0, 1)
	}
	return at, false
}

// schedule gives a record the moment its words name. The user channel can put
// something off, and so can the project's own board, but only in plain words for
// it and without a deadline, because "from" or "after" can stand beside any date.
// A report's question never can: “Defer it until May?” has to be answered now. A
// deadline is no reason to wait. A date from the lead is a deadline that it states.
func (r *Record) schedule(text string, loc *time.Location) bool {
	limit, follow := deadlineBy.MatchString(notBefore.ReplaceAllString(text, " ")), false
	switch r.Who {
	case User:
		follow = putOff.MatchString(text) || laterBy.MatchString(text) && (!limit || r.Kind == Hold)
	case Board:
		follow = !limit && planned.MatchString(text)
	}
	if !follow && !limit {
		return false
	}
	said := r.At
	if r.Day { // a date alone is that day here, whatever the zone
		said = time.Date(said.Year(), said.Month(), said.Day(), 0, 0, 0, 0, loc)
	}
	due, day := dueIn(text, said, loc)
	if due.IsZero() {
		return false
	}
	r.Due, r.DueDay, r.DueBy = due, day, Deadline
	if follow {
		r.DueBy = FollowUp
	}
	return true
}

// sentences splits a message. Quoted lines and code are not the speaker's own
// words, so they are left out and counted. Of a message with very many, the ones
// in the middle are left out, and their number is returned apart.
func sentences(text string) (out []string, skipped, over int) {
	inFence, quoted := "", false
	var kept []string
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		mark := fence.FindString(line)
		switch {
		case inFence != "":
			if mark == line && strings.HasPrefix(mark, inFence) {
				inFence = ""
			}
			continue
		case mark != "":
			inFence = mark
			skipped++
			continue
		}
		line = bullet.ReplaceAllString(line, "")
		if strings.HasPrefix(line, ">") || quoted && line != "" {
			if !quoted {
				skipped++
			}
			quoted = true
			continue
		}
		quoted = false
		kept = append(kept, line)
	}
	list := strings.Split(sentenceEnd.ReplaceAllString(strings.Join(kept, "\n"), "$1\x00"), "\x00")
	for _, s := range list {
		s = strings.TrimSpace(strings.NewReplacer("**", "", "’", "'", "‘", "'").Replace(s))
		if strings.Trim(s, " .,:;!?-") != "" {
			out = append(out, s)
		}
	}
	if over = len(out) - maxSentences; over > 0 {
		return slices.Delete(out, maxSentences/2, maxSentences/2+over), skipped, over
	}
	return out, skipped, 0
}

// reported is true if a sentence can hold somebody else's words. The reader lets
// only the short label of a control through, as in: the "Save" button.
func reported(text string) bool {
	rest := labels.ReplaceAllStringFunc(text, func(q string) string {
		if len(strings.Fields(q)) > 3 {
			return q
		}
		return ""
	})
	return strings.ContainsAny(rest, "\"“”")
}

// talk is what the messages of one conversation say.
type talk struct {
	records []*Record // oldest first
	skipped int       // sentences left out on purpose
	older   int       // messages that fit no rule and are not among the latest
	cut     bool      // some records that a rule chose are not here
	left    Latest    // the latest messages with a part that was not kept on purpose
	lost    Latest    // the same, or with a part there was no room for
	undated bool      // such a message has no time
	passed  []Item    // messages with a handoff in them, of which nothing is here
}

// passes reports whether a message holds a handoff of another session. It needs the
// whole message, because the words that tell can be in a part that is not kept.
func passes(text string) bool {
	return handoff.MatchString(text) || slices.ContainsFunc(clauses(text), handoff.MatchString)
}

func clauses(text string) []string {
	return slices.DeleteFunc(strings.Split(breakAt.ReplaceAllString(text, "$1\x00"), "\x00"), func(s string) bool { return strings.TrimSpace(s) == "" })
}

// converse reads the messages of one conversation as records.
func converse(source string, items []Item, loc *time.Location) (t talk) {
	items = slices.DeleteFunc(slices.Clone(items), func(m Item) bool {
		if !passes(m.Text) {
			return false
		}
		t.passed = append(t.passed, m)
		return true
	})
	slices.SortStableFunc(items, func(a, b Item) int { return a.At.Compare(b.At) })
	var out, said []*Record
	for _, m := range items {
		list, left, over := sentences(m.Text)
		t.skipped += left
		missing := left + over
		who := Lead
		if m.Role == "user" {
			who = User
		}
		long := len(m.Text) > longMessage
		var held *Record
		var chosen, rest []*Record
		for n, raw := range list {
			text, bad := tidy(raw, maxQuote)
			if bad {
				t.skipped++
				missing++
				continue
			}
			id := opaque(source, m.ID, strconv.Itoa(n))
			r := &Record{ID: id, own: id, N: n, Source: source, Part: conversation, Who: who, Kind: Said, Title: text, At: m.At}
			switch {
			case reported(text):
			case m.Role == "user":
				r.user(text, loc)
			default:
				r.lead(text, loc)
			}
			if r.Title = checkoutsource.Clean(r.Title, maxText); r.Title != text {
				r.Quote = text
			}
			if long && r.Who == User && r.Kind != Said {
				r.Note = "From a long message, which can include pasted or relayed text."
			}
			if r.Kind == FollowUp && held != nil && held.Due.IsZero() { // “Hold publishing. Ask me again at 8 PM.”
				held.Due, held.DueDay, held.DueBy = r.Due, r.DueDay, r.DueBy
				r.Kind = Said // it stays beside the hold
			}
			if r.Kind == Hold {
				held = r
			}
			if r.Kind == Ask || r.Kind == Blocker { // the same words again are the same request
				r.ID = opaque(source, string(r.Kind), strings.ToLower(r.Title))
			}
			if r.Kind == Said {
				rest = append(rest, r)
			} else {
				chosen = append(chosen, r)
			}
		}
		if missing > 0 {
			t.left.note(who, m.At)
			t.lost.note(who, m.At)
			t.undated = t.undated || m.At.IsZero()
		}
		chosen, rest = most(chosen, rest, m.Role == "lead")
		plain := len(chosen) == 0
		if plain {
			if len(rest) == 0 {
				continue
			}
			chosen, rest = rest[:1], rest[1:]
		}
		if n := beside(chosen, rest); n > 0 {
			missing += n
			t.lost.note(who, m.At)
		}
		for _, r := range chosen {
			r.Cut = missing
		}
		if plain {
			said = append(said, chosen...)
		} else {
			out = append(out, chosen...)
		}
	}
	out, again := repeated(out)
	said = append(said, again...)
	slices.SortStableFunc(said, func(a, b *Record) int { return a.At.Compare(b.At) })
	replies(out, items)
	if n := len(out) - maxFromTalk; n > 0 {
		for _, r := range out[:n] {
			t.lost.note(r.Who, r.At)
		}
		out, t.cut = out[n:], true
	}
	if n := len(said) - maxSaid; n > 0 {
		for _, r := range said[:n] {
			t.lost.note(r.Who, r.At)
		}
		said, t.older = said[n:], n
	}
	t.records = append(out, said...)
	slices.SortStableFunc(t.records, func(a, b *Record) int { return a.At.Compare(b.At) })
	return t
}

// ahead orders what is true before what is not.
func ahead(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

// most limits how many records one message gives. What can wait for something
// goes first. Then a user message counts from its start, and one of the lead from
// its end. The others become part of what is said beside them.
func most(chosen, rest []*Record, lead bool) (_, _ []*Record) {
	if len(chosen) <= maxOfOne {
		return chosen, rest
	}
	if lead {
		slices.Reverse(chosen)
	}
	slices.SortStableFunc(chosen, func(a, b *Record) int { return ahead(a.waits(), b.waits()) })
	place := func(a, b *Record) int { return a.N - b.N }
	rest = append(rest, chosen[maxOfOne:]...)
	chosen = chosen[:maxOfOne]
	slices.SortFunc(chosen, place)
	slices.SortFunc(rest, place)
	return chosen, rest
}

// beside keeps the other sentences of a message with the statement they follow,
// because one of them can qualify it without any word that a rule knows. If they
// are too much, the longest go, and their number is returned.
func beside(chosen, rest []*Record) (cut int) {
	short := slices.Clone(rest)
	slices.SortStableFunc(short, func(a, b *Record) int {
		// What a rule chose stays first.
		return cmp.Or(ahead(a.Kind != Said, b.Kind != Said), len(a.words())-len(b.words()))
	})
	size, kept := 0, map[*Record]bool{}
	for _, r := range short {
		if n := len(r.words()); size+n <= maxNearby {
			size, kept[r] = size+n, true
		}
	}
	last := map[*Record]int{}
	for _, r := range rest {
		if !kept[r] {
			cut++
			continue
		}
		at := chosen[0]
		for _, c := range chosen {
			if c.N < r.N {
				at = c
			}
		}
		switch n, some := last[at]; {
		case some && r.N == n+1:
			at.Nearby += " "
		case some: // something else stood between them
			at.Nearby += " … "
		}
		at.Nearby += r.words()
		last[at] = r.N
	}
	return cut
}

// user reads one sentence of the user channel. There is no rule for a yes, a
// "go ahead" or a "done": such words stay a plain message.
func (r *Record) user(text string, loc *time.Location) {
	switch {
	case strings.HasSuffix(text, "?"):
	case reminds.MatchString(text) && r.schedule(text, loc):
		r.Kind = FollowUp
	case holds.MatchString(text) && !notHolds.MatchString(text):
		r.Kind = Hold
		r.schedule(text, loc)
	case intends.MatchString(text):
		r.Kind = Intent
	}
}

func (r *Record) lead(text string, loc *time.Location) {
	switch {
	case withdraws.MatchString(text):
		r.Kind = Correction
	case asksWant.MatchString(text):
		r.Kind, r.Title = Ask, "Decide whether to "+asksWant.FindStringSubmatch(text)[1]
	case asksLead.MatchString(text):
		title := []rune(asksLead.FindStringSubmatch(text)[1])
		r.Kind, r.Title = Ask, strings.ToUpper(string(title[:1]))+string(title[1:])
		r.schedule(text, loc)
	case deadlineBy.MatchString(text) && !hedge.MatchString(text) && r.schedule(text, loc):
		r.Kind = Deadline
	case problem.MatchString(text) && !hedge.MatchString(text):
		r.Kind = Blocker
	case outcome.MatchString(text) && !hedge.MatchString(text):
		r.Kind = Outcome
	}
}

// repeated keeps the newest of the requests, or problems, with the same words. An
// earlier one can take back what else its message says, so it moves beside that. If
// nothing else of the message is a record, it is returned as a plain message.
func repeated(list []*Record) (out, again []*Record) {
	last, times := map[string]*Record{}, map[string]int{}
	for _, r := range list {
		last[r.ID] = r
		times[r.ID]++
	}
	for _, r := range list {
		switch n := times[r.ID]; {
		case last[r.ID] == r:
			if n > 1 {
				r.Note = fmt.Sprintf("Said %d times in the last seven days.", n)
			}
			out = append(out, r)
		case last[r.ID].message() != r.message() && r.moves(list, last):
		case r.Nearby != "":
			again = append(again, &Record{ID: r.own, own: r.own, Source: r.Source, Part: r.Part, Who: r.Who, Kind: Said, Title: checkoutsource.Clean(r.words(), maxText), Quote: r.Quote, Nearby: r.Nearby, Cut: r.Cut, At: r.At})
		}
	}
	return out, again
}

// moves puts a statement beside the one that it follows in its message, or before the
// first, and reports whether one of them stays.
func (r *Record) moves(list []*Record, last map[string]*Record) bool {
	var at *Record
	for _, x := range list {
		if x.message() == r.message() && last[x.ID] == x && (at == nil || x.N < r.N) {
			at = x
		}
	}
	if at == nil {
		return false
	}
	at.Nearby = strings.Join(slices.DeleteFunc([]string{at.Nearby, r.words(), r.Nearby}, func(s string) bool { return s == "" }), " … ")
	return true
}

// replies notes that something came after a request or a hold. It cannot tell
// what that settles. The request becomes unclear, and never leaves the list.
func replies(list []*Record, items []Item) {
	for _, r := range list {
		if r.At.IsZero() {
			continue
		}
		for _, m := range items {
			if m.Role != "user" || !m.At.After(r.At) {
				continue
			}
			if r.Kind == Ask {
				r.Replied = true
				break
			}
			if r.Kind == Hold && about(r.Title, m.Text) {
				r.Replied, r.Note = true, join(r.Note, "A later user message is about this too. Read both, because nothing here decides if the hold still stands.")
				break
			}
		}
	}
}

func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " ")
}

// ---- what does not fit together ----

// when compares two records: -1, 0 for not known, or 1. A date without a time
// says nothing about another record of the same day.
func when(a, b *Record, loc *time.Location) int {
	if a.At.IsZero() || b.At.IsZero() {
		return 0
	}
	if !a.Day && !b.Day {
		return a.At.Compare(b.At)
	}
	return strings.Compare(a.date(loc), b.date(loc))
}

// date is the day a record belongs to. One that only has a day keeps it, in
// whatever zone it is looked at.
func (r *Record) date(loc *time.Location) string {
	if r.Day {
		return r.At.UTC().Format(time.DateOnly)
	}
	return r.At.In(loc).Format(time.DateOnly)
}

// future is true for what is dated after now. It cannot have happened yet.
func (r *Record) future(now time.Time, loc *time.Location) bool {
	if r.Day {
		return r.date(loc) > now.In(loc).Format(time.DateOnly)
	}
	return r.At.After(now)
}

var (
	grammar = strings.Fields("a an the is are was were be been has have please")
	ended   = strings.Fields("passed passes finished completed complete done")
	failing = strings.Fields("blocked stuck failed fails failing")
)

// terms are all words of a statement in their order, without grammar. Unlike the
// words of a topic they keep every number, “old”, “new” and the A of “phone A”.
func terms(s string) (out []string) {
	for n, w := range strings.Fields(s) {
		if w = strings.TrimRight(strings.TrimLeft(w, "\"“("), ".,:;!?\"”)"); n == 0 {
			w = strings.ToLower(w)
		}
		if w != "" && !slices.Contains(grammar, w) {
			out = append(out, strings.ToLower(w))
		}
	}
	return out
}

// sameAction reports whether text names the action that was asked for, and nothing
// else: the same verb before or after exactly the same object. “Unlock the test
// phone” fits “the test phone unlock”, and neither “the new test phone unlock” nor
// “the test phone build”.
func sameAction(asked, text []string) bool {
	last := len(asked) - 1
	if last < 1 || len(text) != len(asked) {
		return false
	}
	verb, object := stem(asked[0]), asked[1:]
	return stem(text[0]) == verb && slices.Equal(text[1:], object) ||
		stem(text[last]) == verb && slices.Equal(text[:last], object)
}

// finishes reports whether a result says that the action itself is over.
func finishes(asked, text string) bool {
	want, got := terms(asked), terms(text)
	if sameAction(want, got) {
		return true
	}
	last := len(got) - 1
	return last > 0 && slices.Contains(ended, got[last]) && sameAction(want, got[:last])
}

// recovers reports whether a result says of exactly the same thing that it works,
// in the place where the problem said that it does not.
func recovers(broken, text string) bool {
	state := func(s string, words []string) (list []string, n int) {
		list = terms(s)
		for i, w := range list {
			if slices.Contains(words, w) {
				list[i] = "*"
				n++
			}
		}
		return list, n
	}
	was, n := state(broken, failing)
	is, m := state(text, append([]string{"fixed"}, ended...))
	return n == 1 && m == 1 && slices.Equal(was, is)
}

// releases reports whether a correction takes a request back by naming exactly
// its action, or exactly its object.
func releases(asked, text string) bool {
	if !released.MatchString(text) {
		return false
	}
	rest := corrected.ReplaceAllString(released.ReplaceAllString(text, " "), " ")
	if hedge.MatchString(rest) || limits.MatchString(rest) {
		return false
	}
	want, got := terms(asked), terms(rest)
	if len(got) > 0 && (got[0] == "to" || got[0] == "for") { // “ignore my earlier request to …”
		got = got[1:]
	}
	return sameAction(want, got) || len(want) > 1 && slices.Equal(got, want[1:])
}

// qualifies reports whether a statement can limit or take back another one.
func qualifies(text string) bool {
	return limits.MatchString(text) || problem.MatchString(text) || corrected.MatchString(text) || disputes.MatchString(text)
}

// settles reports whether by, which has to be newer by the time its own source
// gives, suggests that r is settled. When something was first seen here is no
// evidence, and neither is what could not be checked or is dated after now. A
// decision is only settled by an answer that is recorded. If anything qualifies by,
// came after it and could, or is missing, r stays open.
func (p *Project) settles(r, by *Record, now time.Time, loc *time.Location) bool {
	if by == r || r.Unchecked || by.Unchecked || r.future(now, loc) || by.future(now, loc) || when(by, r, loc) <= 0 {
		return false
	}
	text := by.words()
	// Words that were replaced or cut, or that point to something, name nothing for sure.
	if r.Title == withheld || by.Title == withheld || !exact(r.Title) || !exact(text) || len(words(r.Title)) < 2 || decides.MatchString(r.Title) {
		return false
	}
	touches := func(said string) bool {
		n, _ := shared(r.Title+" "+text, said)
		return n > 0
	}
	if beside := strings.TrimSpace(by.Nearby + " " + by.Detail); hedge.MatchString(beside) || qualifies(beside) || touches(by.Nearby) {
		return false
	}
	switch {
	case by.Kind == Correction:
		if r.Kind != Ask || !releases(r.Title, text) {
			return false
		}
	case hedge.MatchString(text), limits.MatchString(text), problem.MatchString(text), by.Who == Report && !outcome.MatchString(text):
		return false
	case r.Kind == Blocker:
		if !recovers(r.Title, text) {
			return false
		}
	case r.Kind == Need || r.Kind == Ask:
		if !finishes(r.Title, text) {
			return false
		}
	default:
		return false
	}
	if p.source(r.Source).unheard(by.At) || p.source(by.Source).unheard(by.At) {
		return false
	}
	return !slices.ContainsFunc(p.Records, func(x *Record) bool {
		if x == r || x == by || x.Part != conversation || when(x, by, loc) < 0 {
			return false
		}
		return touches(x.words()+" "+x.Nearby) || qualifies(x.words()) || qualifies(x.Nearby)
	})
}

const maxChecks = 3 // for one project

// againstHold is the rule for something that goes against a standing hold. It is
// kept in Record.State, because it matters more than the others.
const againstHold = "against a hold"

// derive links records of one project that may belong together. It suggests, it
// never closes an explicit record, and every link names what it rests on.
func (p *Project) derive(now time.Time, loc *time.Location) {
	earlier := map[string]*Record{}
	p.Records = slices.DeleteFunc(p.Records, func(r *Record) bool {
		if r.Source == thread {
			earlier[r.ID] = r
		}
		return r.Source == thread
	})
	var results []*Record
	for _, r := range p.Records {
		if r.Settled == Likely {
			r.Settled = ""
		}
		r.Refs = nil
		switch {
		case !r.Gone.IsZero():
		case r.Kind == Outcome, r.Kind == Correction:
			results = append(results, r)
		}
	}
	slices.SortStableFunc(results, func(a, b *Record) int { return cmp.Or(b.At.Compare(a.At), strings.Compare(a.ID, b.ID)) })
	var checks []*Record
	suggest := func(rule, title, why string, refs ...*Record) {
		if p.moot(rule, refs[0], refs[1]) {
			return
		}
		c := &Record{Source: thread, Part: thread, Kind: Check, Who: Thread, State: rule, Title: title, Detail: why, First: now, Last: now}
		parts := []string{p.ID, rule}
		for _, r := range refs {
			c.Refs, parts = append(c.Refs, r.ID), append(parts, r.ID)
			c.Unchecked = c.Unchecked || r.Unchecked
			if r.At.After(c.At) {
				c.At, c.Day = r.At, r.Day
			}
		}
		c.ID = opaque(parts...)
		c.Rev = digest(title, why)
		checks = append(checks, c)
	}
	for _, r := range p.Records {
		open, gone := r.waits(), !r.Gone.IsZero()
		if open && (gone || !r.Explicit()) {
			if i := slices.IndexFunc(results, func(c *Record) bool { return p.settles(r, c, now, loc) }); i >= 0 {
				r.Settled, r.Refs = Likely, []string{results[i].ID}
				continue
			}
		}
		for _, c := range results {
			if c.Kind != Outcome || c == r || !about(r.Title, c.Title) {
				continue
			}
			order := when(c, r, loc)
			switch {
			case open && (r.Kind == Need || r.Kind == Ask || r.Kind == Question || r.Kind == Decision),
				open && r.Kind == Blocker && !r.Explicit() && order > 0:
				r.Refs = []string{c.ID} // the page says that a result may already cover it
			case !gone && r.Kind == Unverified:
				suggest("unverified", c.Title, "Reported as done, while “"+r.Title+"” is still listed as not verified.", c, r)
			case open && !gone && r.Kind == Blocker && order <= 0:
				why := "A result was reported, and “" + r.Title + "” came later."
				if order == 0 {
					why = "A result and “" + r.Title + "” do not fit together, and their order is not known."
				}
				suggest("blocked", c.Title, why, c, r)
			case open && !gone && r.Kind == Hold && !r.Replied && order >= 0 && breaks(r.Title, c.Title):
				why := "Reported after a hold: “" + r.Title + "”"
				if order == 0 {
					why = "There is also a hold: “" + r.Title + "” Which came first is not known."
				}
				suggest(againstHold, c.Title, why, c, r)
			default:
				continue
			}
			break // the newest result is enough
		}
		// Work that goes on although the user channel put the same thing on hold.
		if r.Kind == Card && r.State == "now" && !gone {
			for _, h := range p.Records {
				if h.Kind == Hold && h.waits() && h.Gone.IsZero() && !h.Replied && breaks(h.Title, r.Title) && when(r, h, loc) >= 0 && !p.closed(h) {
					suggest(againstHold, r.Title, "In progress on the board, and there is a hold: “"+h.Title+"”", r, h)
					break
				}
			}
		}
	}
	slices.SortStableFunc(checks, func(a, b *Record) int {
		return cmp.Or(ahead(a.State == againstHold, b.State == againstHold), b.At.Compare(a.At), strings.Compare(a.ID, b.ID))
	})
	for _, c := range checks[:min(len(checks), maxChecks)] {
		if p.record(c.ID) != nil {
			continue
		}
		if was := earlier[c.ID]; was != nil {
			c.First, c.Changed = was.First, was.Changed
			if was.Rev != c.Rev {
				c.Changed = now
			}
		}
		p.Records = append(p.Records, c)
	}
}
