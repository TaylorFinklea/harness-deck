package status

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

const example = `# NowGlass status
As of 2026-12-10

## App Store 1.0
### [done] Accounts
- Sign in with Apple
- Deletion and export
### [now] Feature complete
- Widgets with push
> Push reliability still open

## Needs you
- Price and launch scope

## Recently delivered
- 2026-12-10 Sign in with Apple live

## Not verified
- Signed-in page after release
`

const header = "# Roadmap\nAs of 2024-02-29\n"

func TestParseExample(t *testing.T) {
	want := Board{
		Title: "NowGlass status",
		AsOf:  "2026-12-10",
		Lanes: []Lane{{
			Name: "App Store 1.0",
			Cards: []Card{
				{State: "done", Title: "Accounts", Items: []string{"Sign in with Apple", "Deletion and export"}},
				{State: "now", Title: "Feature complete", Items: []string{"Widgets with push"}, Note: "Push reliability still open"},
			},
		}},
		NeedsYou:    []string{"Price and launch scope"},
		Delivered:   []Delivery{{Date: "2026-12-10", Text: "Sign in with Apple live"}},
		NotVerified: []string{"Signed-in page after release"},
	}
	for _, tc := range []struct{ name, input string }{
		{"LF", example},
		{"CRLF and trailing whitespace", " \t\r\n" + strings.ReplaceAll(example, "\n", " \t\r\n") + "\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, problems := Parse([]byte(tc.input))
			if len(problems) != 0 || !reflect.DeepEqual(got, want) {
				t.Fatalf("Parse() = %#v, %#v, want %#v with no problems", got, problems, want)
			}
		})
	}
}

func TestParseProblems(t *testing.T) {
	longText := strings.Repeat("界", 121)
	for _, tc := range []struct {
		name  string
		input string
		lines []int
	}{
		{"1 empty title", "# \nAs of 2026-12-10", []int{1}},
		{"1 missing title", "\nAs of 2026-12-10", []int{2}},
		{"2 non-leap date", "# Roadmap\nAs of 2026-02-29", []int{2}},
		{"2 short day", "# Roadmap\nAs of 2026-12-9", []int{2}},
		{"2 missing date before section", "# Roadmap\n\n## Needs you", []int{3}},
		{"2 missing date at end", "# Roadmap\n", []int{2}},
		{"3 duplicate reserved section", header + "## Needs you\n## nEeDs YoU", []int{4}},
		{"3 duplicate lane", header + "## Lane\n### [done] Card\n## lANE\n### [now] Card", []int{5}},
		{"3 duplicate Unicode lane", header + "## Σ\n### [done] Card\n## ς\n### [now] Card", []int{5}},
		{"3 empty lane", header + "## Lane\n\n## Needs you", []int{3}},
		{"3 missing section name", header + "## ", []int{3}},
		{"4 invalid state", header + "## Lane\n### [Done] Card", []int{4}},
		{"4 missing state", header + "## Lane\n### Card", []int{4}},
		{"4 empty card title", header + "## Lane\n### [next] ", []int{4}},
		{"4 seventh bullet", header + "## Lane\n### [done] Card\n" + strings.Repeat("- item\n", 7), []int{11}},
		{"4 second note", header + "## Lane\n### [done] Card\n> first\n> second", []int{6}},
		{"4 empty bullet and note", header + "## Lane\n### [done] Card\n- \n> ", []int{5, 6}},
		{"5 unformatted delivery", header + "## Recently delivered\n- tested", []int{4}},
		{"5 impossible delivery date", header + "## Recently delivered\n- 2026-04-31 tested", []int{4}},
		{"5 year zero", header + "## Recently delivered\n- 0000-01-01 tested", []int{4}},
		{"5 empty delivery text", header + "## Recently delivered\n- 2026-12-10 ", []int{4}},
		{"5 sixth delivery", header + "## Recently delivered\n" + strings.Repeat("- 2026-12-10 tested\n", 6), []int{9}},
		{"5 note in reserved section", header + "## Not verified\n> test", []int{4}},
		{"6 unexpected card before section", header + "### [now] Card", []int{3}},
		{"6 card in reserved section", header + "## Not verified\n### [now] Card", []int{4}},
		{"6 bullet and note before card", header + "## Lane\n- item\n> note\n### [done] Card", []int{4, 5}},
		{"6 content before H1", "paragraph\n" + header, []int{1}},
		{"6 second H1", header + "# Extra", []int{3}},
		{"6 unsupported lines", header + "## Lane\n### [frozen] Card\nparagraph\n  - nested\n* other\n1. other\n| table |\n```\n<!-- comment -->\n#### deep\n- - nested", []int{5, 6, 7, 8, 9, 10, 11, 12, 13}},
		{"7 file cap and later error", header + "## Needs you\n" + strings.Repeat("\n", 57) + "- item\n* other", []int{61, 62}},
		{"7 title cap", "# " + longText + "\nAs of 2026-12-10", []int{1}},
		{"7 section name cap", header + "## " + longText + "\n### [next] Card", []int{3}},
		{"7 card title cap", header + "## Lane\n### [later] " + longText, []int{4}},
		{"7 bullet and note caps", header + "## Lane\n### [now] Card\n- " + longText + "\n> " + longText, []int{5, 6}},
		{"7 delivery text cap", header + "## Recently delivered\n- 2026-12-10 " + longText, []int{4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, problems := Parse([]byte(tc.input))
			var lines []int
			for _, problem := range problems {
				lines = append(lines, problem.Line)
				if problem.Message == "" {
					t.Errorf("problem on line %d has no message", problem.Line)
				}
			}
			if !reflect.DeepEqual(lines, tc.lines) {
				t.Fatalf("problems = %#v, want problems on lines %v", problems, tc.lines)
			}
		})
	}
}

func TestParseAtLimits(t *testing.T) {
	text := strings.Repeat("界", 120)
	input := header + "## Lane\n### [next] " + text + "\n" + strings.Repeat("- "+text+"\n", 6) +
		"> " + text + "\n## Recently delivered\n" + strings.Repeat("- 2026-12-10 "+text+"\n", 5) +
		strings.Repeat("\n", 41) + "## needs YOU\n## NOT VERIFIED\n\t\n\n"
	board, problems := Parse([]byte(input))
	if len(problems) != 0 || len(board.Lanes) != 1 || len(board.Delivered) != 5 {
		t.Fatalf("Parse() = %#v, %#v", board, problems)
	}
	if got := board.Lanes[0].Cards[0]; got.Title != text || len(got.Items) != 6 || got.Note != text {
		t.Errorf("card = %#v", got)
	}
	if got := board.Delivered[0].Text; got != text {
		t.Errorf("delivery = %q, want %q", got, text)
	}
}

func TestParseRecoversValidParts(t *testing.T) {
	input := `unexpected
# Roadmap
As of 2026-02-30
## Lane
### [now] Good
- first
### [wrong] Bad
- belongs to bad card
### [later] Another
## lANE
- extra before a card
### [next] Duplicate
## Needs you
- keep
## needs you
- discard
> wrong kind of content
## Recently delivered
- 2026-12-10
- 2026-12-10 shipped
`
	board, problems := Parse([]byte(input))
	want := Board{
		Title: "Roadmap",
		Lanes: []Lane{{Name: "Lane", Cards: []Card{
			{State: "now", Title: "Good", Items: []string{"first"}},
			{State: "later", Title: "Another", Items: []string{}},
		}}},
		NeedsYou:    []string{"keep"},
		Delivered:   []Delivery{{Date: "2026-12-10", Text: "shipped"}},
		NotVerified: []string{},
	}
	if !reflect.DeepEqual(board, want) {
		t.Errorf("board = %#v, want %#v", board, want)
	}
	var lines []int
	for _, problem := range problems {
		lines = append(lines, problem.Line)
	}
	if wantLines := []int{1, 3, 7, 10, 11, 15, 17, 19}; !reflect.DeepEqual(lines, wantLines) {
		t.Errorf("problems = %#v, want lines %v", problems, wantLines)
	}
}

func TestParseEmptySlices(t *testing.T) {
	board, _ := Parse(nil)
	data, err := json.Marshal(board)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"title":"","as_of":"","lanes":[],"needs_you":[],"delivered":[],"not_verified":[]}`
	if string(data) != want {
		t.Errorf("JSON = %s, want %s", data, want)
	}
}

func TestSkeleton(t *testing.T) {
	today := time.Date(2026, 12, 10, 23, 0, 0, 0, time.FixedZone("local", -6*60*60))
	for _, tc := range []struct{ title, want string }{
		{"NowGlass status", "NowGlass status"},
		{"\t ", "Project status"},
		{"my\r\nproject", "my project"},
		{strings.Repeat("界", 121), strings.Repeat("界", 120)},
	} {
		board, problems := Parse([]byte(Skeleton(tc.title, today)))
		if len(problems) != 0 || board.Title != tc.want || board.AsOf != "2026-12-10" {
			t.Errorf("Skeleton(%q) parses as %#v, %#v", tc.title, board, problems)
		}
	}
}

func TestParseAcceptsBOMAndNumberedText(t *testing.T) {
	data := "\ufeff# T\nAs of 2026-12-01\n\n## Needs you\n- 3. Fix login\n- 2) retry\n"
	board, problems := Parse([]byte(data))
	if len(problems) != 0 {
		t.Fatalf("problems = %+v, want none", problems)
	}
	if board.Title != "T" || len(board.NeedsYou) != 2 {
		t.Errorf("board = %+v", board)
	}
}

func TestParseRejectsNestedMarkerInDelivery(t *testing.T) {
	data := "# T\nAs of 2026-12-01\n\n## Recently delivered\n- 2026-12-01 - nested\n"
	board, problems := Parse([]byte(data))
	if len(problems) != 1 || problems[0].Line != 5 {
		t.Fatalf("problems = %+v, want one on line 5", problems)
	}
	if len(board.Delivered) != 0 {
		t.Errorf("delivered = %+v, want none", board.Delivered)
	}
}
