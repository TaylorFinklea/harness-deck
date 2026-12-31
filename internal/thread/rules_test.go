package thread

import (
	"fmt"

	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/threadsource"
)

// What the wording rules make of a source, and what they leave open.

func TestWordsInAConversationNeverAuthorize(t *testing.T) {
	t.Parallel()
	at := noon.Add(-time.Hour)
	for text, want := range map[string]Kind{
		"Yes, go ahead and publish the docs.":         Said,
		"Approved":                                    Said,
		"I approve the release and it is done.":       Said,
		"Don't publish the docs yet.":                 Hold,
		"Please hold the release until Friday.":       Hold,
		"Don't forget the changelog.":                 Said,
		"The app must work without an account.":       Intent,
		"Ask me again at 8:30 PM.":                    FollowUp,
		"Remind me about the invoice.":                Said,
		"He wrote “don't publish the docs” in a note": Said,
		"> Don't publish the docs":                    "",
		"```\nDon't publish the docs\n```":            "",
		"My password is garden-gate, don't share it.": "",
		"Don't publish until 8 PM UTC.":               Hold,
	} {
		list := converse("s", []Item{user("m", at, text)}, noon.Location()).records
		got := Kind("")
		if len(list) > 0 {
			got = list[0].Kind
		}
		if got != want || len(list) > 1 {
			t.Errorf("%q is %q, want %q", text, got, want)
		}
		if got == Hold && strings.Contains(text, "UTC") && !list[0].Due.IsZero() {
			t.Error("a time in another zone must not become a time here")
		}
	}
	for text, want := range map[string]Kind{
		"Should I publish the docs tonight?":            Ask,
		"Can you unlock the test phone?":                Ask,
		"The upload failed twice.":                      Blocker,
		"All browser tests passed.":                     Outcome,
		"The tests will be done once you unlock it.":    Said,
		"No tests failed.":                              Said,
		"The store deadline is 2026-12-28.":             Deadline,
		"The test phone is no longer needed.":           Correction,
		"Do you want me to use token=abcdefgh12345678?": "",
	} {
		list := converse("s", []Item{lead("m", at, text)}, noon.Location()).records
		if got := append(list, &Record{})[0].Kind; got != want {
			t.Errorf("%q is %q, want %q", text, got, want)
		}
	}
}

func TestOneMessageCannotCrowdOutTheRest(t *testing.T) {
	t.Parallel()
	text := ""
	for i := range 30 {
		text += fmt.Sprintf("The part %c%c must stay as it is.\n", 'a'+i%26, 'a'+i/26)
	}
	list := converse("s", []Item{user("m", noon, text)}, noon.Location()).records
	if len(list) != maxOfOne || !strings.HasSuffix(list[maxOfOne-1].Nearby, "The part db must stay as it is.") || list[0].Cut != 0 {
		t.Errorf("%d records, and the rest has to stand beside the last: %+v", len(list), list[len(list)-1])
	}
}

func TestTimesAreReadOnlyWhenPlain(t *testing.T) {
	t.Parallel()
	loc := noon.Location() // a Wednesday
	for text, want := range map[string]string{
		"at 8:30 PM":                 "2026-12-23 20:30",
		"at 9 am":                    "2026-12-24 09:00",
		"at 17:45":                   "2026-12-23 17:45",
		"tomorrow at 9 AM":           "2026-12-24 09:00",
		"on Friday":                  "2026-12-25 day",
		"by wednesday":               "2026-12-30 day",
		"on 2026-12-28 at 5 PM":      "2026-12-28 17:00",
		"after Jan 3":                "2027-01-03 day",
		"in 90 minutes":              "2026-12-23 13:30",
		"at 8 PM or 9 PM":            "",
		"Friday or Saturday":         "",
		"on 2026-02-31":              "",
		"on Feb 31":                  "",
		"at 8 PM PST":                "",
		"soon":                       "",
		"version 1.2.3 of the board": "",
	} {
		due, day := dueIn(text, noon, loc)
		got := ""
		if !due.IsZero() {
			if got = due.Format("2006-01-02 15:04"); day {
				got = due.Format("2006-01-02") + " day"
			}
		}
		if got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	if due, _ := dueIn("at 8 PM", time.Time{}, loc); !due.IsZero() {
		t.Error("without the time of the message there is no telling which day it means")
	}
}

func TestOnlyTheHeldActionBreaksAHold(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"The planting guide was published.": true,
		"Published the new planting guide":  true,
		"Guided planting":                   false,
		"The planting guide is ready.":      false,
		"The price list was published.":     false,
	} {
		if got := breaks("Don't publish the planting guide yet.", text); got != want {
			t.Errorf("%q: %t", text, got)
		}
	}
}

func TestOnlyTheActionItselfSettlesARequest(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return noon.Add(time.Duration(m-60) * time.Minute) }
	const unlock, done = "Can you unlock the test phone?", "The test phone unlock is complete."
	for _, c := range []struct {
		name string
		says []string // the lead, one minute apart
		want string
	}{
		{"the action", []string{unlock, done}, Likely},
		{"a withdrawal", []string{unlock, "The test phone is no longer needed."}, Likely},
		{"a corrected need", []string{unlock, "Correction: the test phone is no longer needed."}, Likely},
		{"a named withdrawal", []string{unlock, "Please ignore my earlier request to unlock the test phone."}, Likely},
		{"the order is reversed", []string{done, unlock}, ""},
		{"in one message", []string{unlock + " " + done}, ""},
		{"only the topic", []string{unlock, "The test phone build passed."}, ""},
		{"topic of a decision", []string{"Should I publish the garden guide?", "The garden guide tests passed."}, ""},
		{"a decision that was done", []string{"Should I publish the garden guide?", "The garden guide was published."}, ""},
		{"a purpose", []string{"Can you unlock the Mac for the live check?", "The Mac live check build passed."}, ""},
		{"more than the action", []string{unlock, "The test phone unlock guide is ready."}, ""},
		{"a verb that topics leave out", []string{"Can you pause the photo upload?", "The photo upload finished."}, ""},
		{"a correction that keeps it open", []string{unlock, "Correction: the test phone is still locked."}, ""},
		{"a correction after the result", []string{unlock, done, "Correction: the test phone is still locked."}, ""},
		{"a plain word after the result", []string{unlock, done, "The test phone is locked again."}, ""},
		{"a sensitive correction", []string{unlock, done, "Correction: the test phone is still locked after the password change."}, ""},
		{"a sensitive word on something else", []string{unlock, done, "Your password manager has an update."}, ""},
		{"a sensitive part of the result", []string{unlock, done + " The password was not accepted at first."}, ""},
		{"a qualified result", []string{unlock, done + " It locks again if the cable moves."}, ""},
		{"a condition", []string{unlock, "If the test phone is no longer needed, say so."}, ""},
		{"another thing is not needed", []string{unlock, "The cable of the test phone is no longer needed."}, ""},
		{"wrong about it", []string{unlock, "I was wrong that the test phone is no longer needed."}, ""},
		{"one device", []string{"Can you unlock the Mac?", "The Mac unlock is complete."}, Likely},
		{"a correction that shares one word", []string{"Can you unlock the Mac?", "The Mac unlock is complete.", "Correction: the Mac is still locked."}, ""},
		{"the verb first", []string{unlock, "Unlocking the test phone is complete."}, Likely},
		{"the same number", []string{"Can you upload build 42?", "The build 42 upload is complete."}, Likely},
		{"another number", []string{"Can you upload build 42?", "The build 41 upload is complete."}, ""},
		{"no number", []string{"Can you upload build 42?", "The build upload is complete."}, ""},
		{"another version", []string{"Can you upload build 1.2?", "The build 1.3 upload is complete."}, ""},
		{"another letter", []string{"Can you unlock test phone A?", "The test phone B unlock is complete."}, ""},
		{"no letter", []string{"Can you unlock test phone A?", "The test phone unlock is complete."}, ""},
		{"the new one and not the old", []string{"Can you unlock the old test phone?", "The new test phone unlock is complete."}, ""},
		{"one of them", []string{"Can you unlock both test phones?", "The test phone unlock is complete."}, ""},
		{"the other way round", []string{"Can you copy phone photos to Mac folder?", "The Mac folder to phone photos copy is complete."}, ""},
		{"ready is not done", []string{unlock, "The test phone unlock is ready."}, ""},
		{"a hidden link", []string{"Can you open the page https://a.example/x?", "The page https://b.example/y open is complete."}, ""},
		{"a withdrawal of another number", []string{"Can you upload build 42?", "The build 41 upload is no longer needed."}, ""},
		{"a withdrawal of the same number", []string{"Can you upload build 42?", "The build 42 upload is no longer needed."}, Likely},
		{"a withdrawal of the new one", []string{"Can you unlock the old test phone?", "The new test phone is no longer needed."}, ""},
		{"a withdrawal does not decide", []string{"Should I publish the garden guide?", "The garden guide is no longer needed."}, ""},
		{"a qualified result that names nothing", []string{unlock, done + " It locked again."}, ""},
		{"another outcome on the same thing", []string{unlock, done, "The test phone reset was verified."}, ""},
		{"another outcome on something else", []string{unlock, done, "The seed list was published."}, Likely},
	} {
		w := newWorld(t, "Garden").talk()
		for i, text := range c.says {
			w.items = append(w.items, lead(fmt.Sprint(i), at(i), text))
		}
		w.init().refresh(time.Hour)
		var ask *Record
		for _, r := range w.state().Projects[0].Records {
			if r.Kind == Ask {
				ask = r
			}
		}
		if ask == nil || ask.Settled != c.want {
			t.Errorf("%s: %+v", c.name, ask)
			continue
		}
		// What only seems to be settled stays in sight, and is one key away from done.
		if list := w.list("unclear"); (c.want == Likely) != strings.Contains(list, "Likely settled//"+ask.Title) {
			t.Errorf("%s: %s", c.name, list)
		}
	}
}

func TestAShortReplyKeepsARequestOpen(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return noon.Add(time.Duration(m-60) * time.Minute) }
	for reply, want := range map[string]string{
		"The unlock didn't work.": "",
		"It is still locked.":     "",
		"It locked itself.":       "",
		"Not on my side.":         "",
		"That failed.":            "",
		"Locked again.":           "",
		"Your phone rang.":        "", // one word of the subject is enough
		"Thanks.":                 Likely,
		"Water the roses today.":  Likely,
	} {
		w := newWorld(t, "Garden").talk()
		w.items = []Item{lead("1", at(0), "Can you unlock the test phone?"), lead("2", at(1), "The test phone unlock is complete."), user("3", at(2), reply)}
		w.init().refresh(time.Hour)
		if r := w.find(Ask, "phone"); r.Settled != want || want == "" && len(r.Refs) != 1 {
			t.Errorf("%q: %+v", reply, r)
		}
		if !strings.Contains(w.list("unclear"), "Unlock the test phone") {
			t.Errorf("%q: it has to stay in sight", reply)
		}
	}
}

func TestAProblemEndsOnlyWithTheSameThing(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return noon.Add(time.Duration(m-60) * time.Minute) }
	for _, c := range [][3]string{
		{"The build 42 upload failed.", "The build 42 upload finished.", Likely},
		{"The build 42 upload failed.", "The build 41 upload finished.", ""},
		{"The old archive failed on leap days.", "The old archive passed on leap days.", Likely},
		{"The old archive failed on leap days.", "The new archive passed on leap days.", ""},
		{"The old archive failed on leap days.", "The old archive passed.", ""},
	} {
		w := newWorld(t, "Garden").talk()
		w.items = []Item{lead("1", at(0), c[0]), lead("2", at(1), c[1])}
		w.init().refresh(time.Hour)
		if r := w.find(Blocker, "failed"); r.Settled != c[2] {
			t.Errorf("%q: %+v", c[1], r)
		}
	}
}

func TestAnUncheckedRequestIsNotSettledByAnotherSource(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.items = []Item{lead("1", noon.Add(-time.Hour), "Can you unlock the test phone?")}
	w.board(0, "2026-12-23", "")
	w.init().refresh(time.Hour)
	w.err = threadsource.ErrReplaced
	w.board(0, "2026-12-24", "## Recently delivered\n- 2026-12-24 Test phone unlocked\n")
	w.refresh(24 * time.Hour)
	if r := w.find(Ask, "phone"); !r.Unchecked || r.Settled != "" || len(r.Refs) != 1 {
		t.Errorf("%+v", r)
	}
	has(t, w.list("unclear"), "Lead asks//Unlock the test phone")
}

func TestWhatIsDatedAheadSettlesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Repeat the bank import\n")
	w.init().refresh(time.Hour)
	w.board(0, "2026-12-23", "## Recently delivered\n- 2026-12-24 Bank import repeated\n")
	w.refresh(time.Hour)
	if r := w.find(Need, "Repeat"); r.Settled != "" || len(r.Refs) != 1 {
		t.Errorf("a delivery of tomorrow: %+v", r)
	}
	w.refresh(24 * time.Hour)
	if r := w.find(Need, "Repeat"); r.Settled != Likely {
		t.Errorf("its day has come: %+v", r)
	}
	now := noon
	p := &Project{}
	ask := &Record{ID: "a", Kind: Ask, Title: "Unlock the test phone", At: now.Add(time.Hour)}
	done := &Record{ID: "b", Kind: Outcome, Title: "The test phone unlock is complete.", At: now.Add(2 * time.Hour)}
	if p.settles(ask, done, now.Add(time.Hour), now.Location()) || !p.settles(ask, done, now.Add(2*time.Hour), now.Location()) {
		t.Error("a time of day counts too")
	}
}

func TestALeftOutSentenceHasATime(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return noon.Add(time.Duration(m-60) * time.Minute) }
	w := newWorld(t, "Garden").talk()
	w.items = []Item{
		user("1", at(0), "Don't publish the garden guide."),
		lead("2", at(1), "Can you unlock the test phone?"),
		lead("3", at(2), "Correction: the test phone is still locked after the password change."),
		lead("4", at(3), "Can you order the seed trays? The password is on the card."),
	}
	w.init().refresh(time.Hour)
	p := w.state().Projects[0]
	if m := p.source(w.find(Ask, "phone").Source).Missing; !m.Left.Lead.Equal(at(3)) || !m.Left.User.IsZero() || !m.Cut.Lead.Equal(at(3)) {
		t.Errorf("%+v", m)
	}
	has(t, w.list("unclear"), "Lead asks//Unlock the test phone")
	has(t, w.list("need"), "Order the seed trays") // its own message says that a part is missing
	has(t, w.shown(), "Part of a final answer of the lead (11:03 AM) was left out, and could change this.", "1 part of this message is not shown.")
	hasNot(t, w.all(), "password")
	if _, _, yes := p.overtaken(w.find(Hold, "guide")); yes {
		t.Error("the lead cannot take back what the user channel said")
	}
	w.items = append(w.items, user("5", at(4), "Forget what I said, the password is on the desk."))
	w.refresh(time.Hour)
	if _, by, yes := w.state().Projects[0].overtaken(w.find(Hold, "guide")); !yes || by != "Part of a user message" {
		t.Errorf("%q", by)
	}

	// What there was no room for keeps things from settling, and doubts nothing.
	long := "The beds are ready. " + strings.Repeat("The long part tells at length how each bed was turned over in spring. ", 60)
	w = newWorld(t, "Garden").talk()
	w.items = []Item{lead("1", at(0), "Can you unlock the test phone?"), lead("2", at(1), "The test phone unlock is complete."), lead("3", at(2), long)}
	w.init().refresh(time.Hour)
	if r := w.find(Ask, "phone"); r.Settled != "" || len(r.Refs) != 1 || w.count("unclear") != 0 {
		t.Errorf("%+v", r)
	}
}

func TestDiscoveryIsNoEvidence(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ day, want string }{{"2026-12-20", ""}, {"2026-12-23", ""}, {"2026-12-24", Likely}} {
		w := newWorld(t, "Garden")
		w.board(0, "2026-12-23", "## Needs you\n- Repeat the bank import\n")
		w.init().refresh(time.Hour)
		w.board(0, "2026-12-24", "## Recently delivered\n- "+c.day+" Bank import repeated\n")
		w.refresh(24 * time.Hour)
		r := w.find(Need, "Repeat")
		if r.Settled != c.want || len(r.Refs) != 1 {
			t.Errorf("%s: %+v", c.day, r)
		}
		if c.want == "" {
			has(t, w.list("unclear"), "Repeat the bank import")
			has(t, w.shown(), "A result may already cover it, so compare the linked record first.")
			continue
		}
		// A result that can no longer be checked settles nothing.
		w.write(filepath.Join(w.conf[0].Checkouts[0], ".docs/ai/STATUS.md"), "not a board")
		w.refresh(time.Hour)
		if r := w.find(Need, "Repeat"); r.Settled != "" || !r.waits() {
			t.Errorf("an unchecked result settled it: %+v", r)
		}
	}
}

func TestOnlyAnAnswerSettlesADecision(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	ask := `{"type":"approval","id":"go","prompt":"Approve the garden guide release"},{"type":"ask","id":"q","prompt":"Release the garden guide?"}`
	w.report("r1", "awaiting-review", "", ask)
	w.board(0, "2026-12-23", "## Needs you\n- Approve the seed order\n- Confirm the test group\n")
	w.init().refresh(time.Hour)
	w.report("r1", "done", "", ask)
	w.board(0, "2026-12-24", "## Recently delivered\n- 2026-12-24 Garden guide released\n- 2026-12-24 Seed order approved\n- 2026-12-24 Test group confirmed\n")
	w.refresh(24 * time.Hour)
	for title, kind := range map[string]Kind{"Approve the garden guide": Decision, "Release the garden": Question, "Approve the seed order": Need, "Confirm the test group": Need} {
		if r := w.find(kind, title); r.Gone.IsZero() || r.Settled != "" || !r.waits() {
			t.Errorf("%+v", r)
		}
		has(t, w.list("unclear"), title)
	}
}

func TestADeadlineIsNotPutOff(t *testing.T) {
	t.Parallel()
	loc := noon.Location()
	for text, want := range map[string]Kind{
		"Renew the certificate from Apple, due 2026-12-28": Deadline,
		"Order seeds again by 2026-12-28":                  Deadline,
		"Pay after the review, no later than 2026-12-28":   Deadline,
		"Follow up with the printer by 2026-12-28":         Deadline,
		"Tell me by 2026-12-28 which plan to buy":          Deadline,
		"Revisit the price by 2026-12-28":                  Deadline,
		"Sign the letter from 2026-12-20":                  "",
		"Follow up with the printer on 2026-12-28":         "",
		"Not before 2026-12-28, look at the price":         FollowUp,
		"Revisit the price on 2026-12-28":                  FollowUp,
		"Ask me again on 2026-12-28":                       FollowUp,
	} {
		for _, who := range []string{Board, Report} {
			want := want
			if who == Report && want == FollowUp { // a question is never put off by its own words
				want = ""
			}
			r := &Record{Who: who, At: noon}
			if r.schedule(text, loc); r.DueBy != want {
				t.Errorf("%s, %q: %q", who, text, r.DueBy)
			}
		}
	}
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Renew the certificate from Apple, due 2026-12-28\n")
	if w.init().refresh(time.Hour); w.count("need") != 1 {
		t.Error("a deadline waits before its day too")
	}
	w.at = w.at.Add(6 * 24 * time.Hour)
	has(t, w.shown(), "Deadline passed")

	w = newWorld(t, "Garden")
	w.report("r1", "awaiting-review", "", `{"type":"approval","id":"a","prompt":"Should we defer the release until 2026-12-28?"},{"type":"ask","id":"b","prompt":"Revisit the price on 2026-12-28?"}`)
	w.init().refresh(time.Hour)
	has(t, w.list("need"), "Decision//Should we defer the release", "Question//Revisit the price")
	if w.count("need") != 2 {
		t.Error(w.list("need"))
	}
}

func TestWhatAMissingMessageMayChangeSettlesNothing(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return noon.Add(time.Duration(m) * time.Minute) }
	setup := func(left Result) *world {
		w := newWorld(t, "Garden").talk()
		w.board(0, "2026-12-23", "## Needs you\n- Check the watering timer\n")
		w.items = []Item{
			user("1", at(-50), "Don't publish the garden guide."),
			lead("2", at(-40), "Can you unlock the soil sensor?"),
			lead("3", at(-30), "The soil sensor unlock is complete."),
			lead("4", at(-20), "The garden guide was published."),
			lead("5", at(-10), "The watering timer passed its check."),
		}
		w.left = left
		w.init().refresh(time.Hour)
		return w
	}
	w := setup(Result{})
	has(t, w.list("need"), "Check//The garden guide was published", "Needs you//Check the watering timer")
	if w.find(Ask, "soil").Settled != Likely || w.list("unclear") != "Likely settled//Unlock the soil sensor" {
		t.Error("with nothing missing the answer is likely")
	}
	for name, left := range map[string]Result{
		"user":    {WithheldUser: 1, Skipped: 1, LastWithheldUser: at(-5)},
		"lead":    {WithheldLead: 1, Skipped: 1, LastWithheldLead: at(-5)},
		"undated": {Partial: true, Reason: "The last record was incomplete."},
	} {
		w := setup(left)
		if r := w.find(Ask, "soil"); r.Settled != "" || len(r.Refs) != 1 {
			t.Errorf("%s: a result in doubt settles nothing: %+v", name, r)
		}
		if w.list("need") != "Needs you//Check the watering timer" {
			t.Errorf("%s: the board's own request has to stay as it was, alone: %s", name, w.list("need"))
		}
		has(t, w.list("unclear"), "Check//The garden guide was published", "Lead asks//Unlock the soil sensor")
	}
	// What is missing is older, or is only the oldest of many, so nothing changes.
	for name, left := range map[string]Result{
		"older": {WithheldUser: 3, WithheldLead: 2, Skipped: 105, Commentary: 100, LastWithheldUser: at(-55), LastWithheldLead: at(-45)},
		"limit": {WithheldUser: 9, Skipped: 9, LastWithheldUser: at(-55), Partial: true, Reason: "Only the latest messages were kept."},
	} {
		if w := setup(left); w.count("unclear") != 1 || w.count("need") != 2 {
			t.Errorf("%s: %s, %s", name, w.list("need"), w.list("unclear"))
		}
	}
	// A hold is only the user channel's to lift.
	w = setup(Result{WithheldLead: 1, Skipped: 1, LastWithheldLead: at(-45)})
	if _, _, yes := w.state().Projects[0].overtaken(w.find(Hold, "guide")); yes {
		t.Error("a missing answer of the lead does not change a hold")
	}
}

func TestALongMessageKeepsItsShortSentences(t *testing.T) {
	t.Parallel()
	filler := strings.Repeat("The long part tells at great length how each of the beds was dug and turned over in the spring. ", 70)
	text := "The guide was published. " + filler + "On the test site. " + filler + "Phones are untested."
	if len(text) < 13000 || len(text) > 16<<10 {
		t.Fatal(len(text))
	}
	got := converse("s", []Item{lead("m", noon, text)}, noon.Location()).records
	if len(got) != 1 || got[0].Kind != Outcome || got[0].Cut < 100 || len(got[0].Nearby) > maxNearby+200 {
		t.Fatalf("%d records, %+v", len(got), got[0])
	}
	has(t, got[0].Nearby, " … On the test site. … ", "Phones are untested.")

	// Requests come before results, and a clipped title keeps its whole sentence.
	text = "Can you unlock the soil sensor?\n" + strings.Repeat("The bed is done.\n", 9) + "Should I " + strings.Repeat("dig and ", 40) + "stop, but only if it is dry?"
	got = converse("s", []Item{lead("m", noon, text)}, noon.Location()).records
	if len(got) != maxOfOne || got[0].Kind != Ask || got[4].Kind != Ask || !strings.HasSuffix(got[4].Title, "…") || !strings.HasSuffix(got[4].Quote, "but only if it is dry?") {
		t.Errorf("%d records, %+v", len(got), got[len(got)-1])
	}
	// Older words that asked for the same, and said more, are not lost.
	got = converse("s", []Item{lead("a", noon, "Can you unlock the sensor? The one in the shed."), lead("b", noon.Add(time.Hour), "Can you unlock the sensor?")}, noon.Location()).records
	if len(got) != 2 || got[0].Kind != Said || got[0].Nearby != "The one in the shed." || got[0].ID == got[1].ID {
		t.Errorf("%+v", got)
	}
	var many []Item
	for i := range maxSaid + 7 {
		many = append(many, user(fmt.Sprint(i), noon.Add(time.Duration(i)*time.Minute), fmt.Sprintf("Thanks for bed %d.", i)))
	}
	if all := converse("s", many, noon.Location()); all.older != 7 || len(all.records) != maxSaid {
		t.Errorf("%d older, %d kept", all.older, len(all.records))
	}
}

func TestAHeadingIsTheFirstSentence(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Choose the launch price. The price page waits for one amount.": "Choose the launch price",
		"Ship v0.3.4 to the test group":                                 "Ship v0.3.4 to the test group",
		"Ask Dr. Reed about the pump":                                   "Ask Dr. Reed about the pump",
		"Use one format, e.g. CSV, for the archive.":                    "Use one format, e.g. CSV, for the archive",
		"Keep receipts here? The drive has room.":                       "Keep receipts here?",
		"No. It failed again.":                                          "No. It failed again",
		"Wait for the reply...":                                         "Wait for the reply...",
		"":                                                              "",
	} {
		if got := heading(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
