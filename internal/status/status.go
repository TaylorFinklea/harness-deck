// Package status parses version 1 of a project's .docs/ai/STATUS.md.
// The first two nonblank lines are a # title and As of YYYY-MM-DD. Each
// following ## heading names a unique section, compared case-insensitively.
// Needs you, Recently delivered, and Not verified are optional flat bullet
// lists. Recently delivered accepts at most five bullets, each starting with
// a YYYY-MM-DD date. Dates must be real calendar dates.
// All other sections are lanes with one or more ### [state] Title cards.
// States are done, now, next, later, and frozen. Each card can have up to six
// flat - text bullets and one > text note. Other line types are invalid.
// Trailing whitespace is trimmed, blank lines are ignored by the grammar,
// and CRLF and a leading byte-order mark are accepted. Lines through the final nonblank line count toward
// the 60-line limit. Names, titles, bullet text, and notes are limited to
// 120 runes each.
package status

import (
	"cmp"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const FileName = "STATUS.md"

const (
	maxLines      = 60
	maxText       = 120
	maxCardItems  = 6
	maxDeliveries = 5
	needsYou      = "Needs you"
	delivered     = "Recently delivered"
	notVerified   = "Not verified"
	titleFormat   = "use # <title> as the first nonblank line"
	dateFormat    = "use As of YYYY-MM-DD after the title, with a real calendar date"
	cardFormat    = "use ### [state] Title with a non-empty title"
)

// Path returns the status file path for a project root.
func Path(projectRoot string) string {
	return filepath.Join(projectRoot, ".docs", "ai", FileName)
}

type Board struct {
	Title       string     `json:"title"`
	AsOf        string     `json:"as_of"`
	Lanes       []Lane     `json:"lanes"`
	NeedsYou    []string   `json:"needs_you"`
	Delivered   []Delivery `json:"delivered"`
	NotVerified []string   `json:"not_verified"`
}

type Lane struct {
	Name  string `json:"name"`
	Cards []Card `json:"cards"`
}

type Card struct {
	State string   `json:"state"`
	Title string   `json:"title"`
	Items []string `json:"items"`
	Note  string   `json:"note,omitempty"`
}

type Delivery struct {
	Date string `json:"date"`
	Text string `json:"text"`
}

type Problem struct {
	Line    int    `json:"line"`
	Message string `json:"message"`
}

type parser struct {
	board    Board
	problems []Problem
	sections []string
}

// Parse returns the valid parts of a status board and its problems in line order.
func Parse(data []byte) (Board, []Problem) {
	lines := strings.Split(strings.TrimPrefix(string(data), "\ufeff"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRightFunc(line, unicode.IsSpace)
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	p := parser{board: Board{
		Lanes:       []Lane{},
		NeedsYou:    []string{},
		Delivered:   []Delivery{},
		NotVerified: []string{},
	}}
	if len(lines) > maxLines {
		p.problem(maxLines+1, fmt.Sprintf("file exceeds %d lines after trailing blank lines are dropped", maxLines))
	}
	body := p.readAsOf(lines, p.readTitle(lines))
	for i := body; i < len(lines); {
		switch {
		case lines[i] == "":
			i++
		case headingLevel(lines[i]) == 2:
			end := nextHeading(lines, i+1, 2)
			p.readSection(lines[i:end], i+1)
			i = end
		default:
			p.unexpected(i+1, lines[i], "use a ## <name> section heading after the date")
			i++
		}
	}
	slices.SortStableFunc(p.problems, func(a, b Problem) int { return cmp.Compare(a.Line, b.Line) })
	return p.board, p.problems
}

func (p *parser) readTitle(lines []string) int {
	if len(lines) == 0 {
		p.problem(1, "missing title, "+titleFormat)
	}
	for i, line := range lines {
		switch {
		case line == "":
		case headingLevel(line) == 1:
			title, hasTitle := strings.CutPrefix(line, "# ")
			if !hasTitle {
				p.problem(i+1, "invalid title, "+titleFormat)
			} else if p.checkText(i+1, title, "title") {
				p.board.Title = title
			}
			return i + 1
		case isAsOfLine(line) || headingLevel(line) == 2:
			p.problem(i+1, "missing title, "+titleFormat)
			return i
		default:
			p.problem(i+1, "unexpected content before the title, "+titleFormat)
		}
	}
	return len(lines)
}

func (p *parser) readAsOf(lines []string, start int) int {
	if start == len(lines) {
		p.problem(start+1, "missing date, "+dateFormat)
	}
	for i := start; i < len(lines); i++ {
		line := lines[i]
		switch {
		case line == "":
		case isAsOfLine(line):
			date, _ := strings.CutPrefix(line, "As of ")
			if validDate(date) {
				p.board.AsOf = date
			} else {
				p.problem(i+1, "invalid date, "+dateFormat)
			}
			return i + 1
		case headingLevel(line) == 2:
			p.problem(i+1, "missing date, "+dateFormat)
			return i
		default:
			p.unexpected(i+1, line, dateFormat)
		}
	}
	return len(lines)
}

func (p *parser) readSection(lines []string, line int) {
	name, hasName := strings.CutPrefix(lines[0], "## ")
	if !hasName {
		p.problem(line, "invalid section heading, use ## <name> with a non-empty name")
		p.readLane(lines[1:], line, "", false)
		return
	}
	keep := p.checkText(line, name, "section name")
	if slices.ContainsFunc(p.sections, func(seen string) bool { return strings.EqualFold(seen, name) }) {
		p.problem(line, "duplicate section name, use each name once regardless of case")
		keep = false
	} else {
		p.sections = append(p.sections, name)
	}
	switch {
	case strings.EqualFold(name, needsYou):
		p.readList(lines[1:], line+1, needsYou, keep)
	case strings.EqualFold(name, delivered):
		p.readList(lines[1:], line+1, delivered, keep)
	case strings.EqualFold(name, notVerified):
		p.readList(lines[1:], line+1, notVerified, keep)
	default:
		p.readLane(lines[1:], line, name, keep)
	}
}

func (p *parser) readLane(lines []string, heading int, name string, keep bool) {
	lane := Lane{Name: name, Cards: []Card{}}
	hasCard := false
	for i := 0; i < len(lines); {
		line := heading + 1 + i
		switch {
		case lines[i] == "":
			i++
		case headingLevel(lines[i]) == 3:
			hasCard = true
			end := nextHeading(lines, i+1, 3)
			if card, valid := p.readCard(lines[i:end], line); valid {
				lane.Cards = append(lane.Cards, card)
			}
			i = end
		default:
			p.unexpected(line, lines[i], "start a card before adding bullets or notes, "+cardFormat)
			i++
		}
	}
	if !hasCard && name != "" {
		p.problem(heading, "lane has no cards, "+cardFormat)
	}
	if keep && len(lane.Cards) > 0 {
		p.board.Lanes = append(p.board.Lanes, lane)
	}
}

func (p *parser) readCard(lines []string, heading int) (Card, bool) {
	card := Card{Items: []string{}}
	marker, hasMarker := strings.CutPrefix(lines[0], "### [")
	state, title, hasTitle := strings.Cut(marker, "] ")
	valid := false
	if hasMarker && hasTitle {
		card.State, card.Title = state, title
		valid = p.checkText(heading, title, "card title")
		switch state {
		case "done", "now", "next", "later", "frozen":
		default:
			p.problem(heading, "invalid card state, use done, now, next, later, or frozen (lowercase)")
			valid = false
		}
	} else {
		p.problem(heading, "invalid card heading, "+cardFormat)
	}
	items, notes := 0, 0
	for i, raw := range lines[1:] {
		line := heading + 1 + i
		switch {
		case raw == "":
		case raw == "-" || strings.HasPrefix(raw, "- "):
			items++
			text, ok := p.readBullet(line, raw)
			if items > maxCardItems {
				p.problem(line, fmt.Sprintf("too many card bullets, use at most %d", maxCardItems))
			} else if ok {
				card.Items = append(card.Items, text)
			}
		case raw == ">" || strings.HasPrefix(raw, "> "):
			notes++
			text := strings.TrimPrefix(raw[1:], " ")
			ok := p.checkText(line, text, "note")
			if notes > 1 {
				p.problem(line, "duplicate note, use at most one > text line per card")
			} else if ok {
				card.Note = text
			}
		default:
			p.unexpected(line, raw, "use flat - text bullets, one > text note, or a new heading")
		}
	}
	return card, valid
}

func (p *parser) readList(lines []string, start int, name string, keep bool) {
	entries := 0
	for i, raw := range lines {
		line := start + i
		if raw == "" {
			continue
		}
		if raw != "-" && !strings.HasPrefix(raw, "- ") {
			p.unexpected(line, raw, "use only flat - text bullets in "+name)
			continue
		}
		if name == delivered {
			entries++
			date, text, _ := strings.Cut(strings.TrimPrefix(raw[1:], " "), " ")
			ok := validDate(date) && text != ""
			if !ok {
				p.problem(line, "invalid delivery, use - YYYY-MM-DD text with a real date and non-empty text")
			}
			if text != "" {
				ok = p.checkText(line, text, "delivery text") && ok
				if listMarker.MatchString(strings.TrimLeftFunc(text, unicode.IsSpace)) {
					p.problem(line, "nested bullet, use a flat - YYYY-MM-DD text bullet")
					ok = false
				}
			}
			if entries > maxDeliveries {
				p.problem(line, fmt.Sprintf("too many deliveries, use at most %d bullets", maxDeliveries))
			} else if keep && ok {
				p.board.Delivered = append(p.board.Delivered, Delivery{Date: date, Text: text})
			}
			continue
		}
		if text, ok := p.readBullet(line, raw); ok && keep {
			switch name {
			case needsYou:
				p.board.NeedsYou = append(p.board.NeedsYou, text)
			case notVerified:
				p.board.NotVerified = append(p.board.NotVerified, text)
			}
		}
	}
}

// listMarker matches text that itself starts with a bullet marker, which is
// how a nested list written on one line shows up ("- - item"). Leading
// numbers are ordinary text: "- 3. Fix login" is a flat bullet.
var listMarker = regexp.MustCompile(`^[-*+](?:[ \t]|$)`)

func (p *parser) readBullet(line int, raw string) (string, bool) {
	text := strings.TrimPrefix(raw[1:], " ")
	ok := p.checkText(line, text, "bullet text")
	if listMarker.MatchString(strings.TrimLeftFunc(text, unicode.IsSpace)) {
		p.problem(line, "nested bullet, use a flat - text bullet")
		ok = false
	}
	return text, ok
}

func (p *parser) checkText(line int, text, field string) bool {
	switch {
	case text == "":
		p.problem(line, "empty "+field+", provide non-empty text")
	case !utf8.ValidString(text):
		p.problem(line, "invalid UTF-8 in "+field+", use UTF-8 text")
	case utf8.RuneCountInString(text) > maxText:
		p.problem(line, fmt.Sprintf("%s exceeds %d characters", field, maxText))
	default:
		return true
	}
	return false
}

func (p *parser) problem(line int, message string) {
	p.problems = append(p.problems, Problem{Line: line, Message: message})
}

func (p *parser) unexpected(line int, raw, allowed string) {
	if headingLevel(raw) == 1 {
		p.problem(line, "only one # title is allowed, "+allowed)
	} else {
		p.problem(line, "unexpected line, "+allowed)
	}
}

func headingLevel(line string) int {
	return len(line) - len(strings.TrimLeft(line, "#"))
}

func nextHeading(lines []string, start, level int) int {
	i := start
	for i < len(lines) && headingLevel(lines[i]) != level {
		i++
	}
	return i
}

func isAsOfLine(line string) bool {
	return line == "As of" || strings.HasPrefix(line, "As of ")
}

func validDate(date string) bool {
	parsed, err := time.Parse(time.DateOnly, date)
	return err == nil && parsed.Year() > 0 && parsed.Format(time.DateOnly) == date
}

// Skeleton generates a valid starter status file: one lane with one card and
// the three reserved sections, empty, so the shape never has to be recalled
// from memory.
func Skeleton(title string, today time.Time) string {
	title = strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(title))
	runes := []rune(title)
	if len(runes) > maxText {
		runes = runes[:maxText]
	}
	title = strings.TrimSpace(string(runes))
	if title == "" {
		title = "Project status"
	}
	date := today.Format(time.DateOnly)
	switch {
	case today.Year() < 1:
		date = "0001-01-01"
	case today.Year() > 9999:
		date = "9999-12-31"
	}
	return fmt.Sprintf(`# %s
As of %s

## Now
### [now] First phase
- First outcome

## Needs you

## Recently delivered

## Not verified
`, title, date)
}
