package manifest

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Words is a question as Deck understood and showed it, in one fixed form: its type, title,
// pills, prompt, options and sides, in order. Deck keeps it with the answer. The raw text
// will not do: a report can spell a field twice, as "prompt" and "Prompt", and only one of
// them is shown.
func Words(b Block) json.RawMessage {
	if InteractiveID(b) == "" {
		return nil
	}
	words, err := json.Marshal(b.Body)
	if err != nil {
		return nil
	}
	return words
}

// Asked is one name for a question with exactly these words. It changes with any of them,
// but not with the layout of the file, and says nothing itself.
func Asked(b Block) string {
	words := []byte(Words(b))
	if words == nil {
		words = b.Raw
	}
	var v any
	if json.Unmarshal(words, &v) == nil {
		if same, err := json.Marshal(v); err == nil { // the order of the fields does not matter
			words = same
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256(words))
}

// ErrSharedID means that an answer could land on the wrong question.
var ErrSharedID = errors.New("Two questions in this report have the same id, so an answer could land on the wrong one. Ask the agent to fix the report.")

// Question is the one interactive block with this id. Answers are filed under the id.
func Question(rep *Report, id string) (Block, error) {
	var found []Block
	for _, b := range rep.Blocks {
		if id != "" && InteractiveID(b) == id {
			found = append(found, b)
		}
	}
	switch len(found) {
	case 0:
		return Block{}, fmt.Errorf("no interactive block %q in this report", id)
	case 1:
		return found[0], nil
	}
	return Block{}, ErrSharedID
}

// QuestionText is a question with all that can be picked, in plain text.
func QuestionText(b Block) string {
	var lines []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			lines = append(lines, s)
		}
	}
	if b.Body != nil {
		add(b.Body.PanelTitle())
		for _, p := range b.Body.PanelPills() {
			add(p.Text)
		}
	}
	switch body := b.Body.(type) {
	case *AskBlock:
		add(body.Prompt)
		switch body.ResolvedMode() {
		case "choice":
			add("Pick one:")
		case "multi":
			add("Pick any:")
		case "yesno":
			add("Yes or no")
		default:
			add("In your own words")
		}
		for _, o := range body.Options {
			add("- " + o)
		}
	case *DecisionBlock:
		add(body.Prompt)
		for _, side := range []CompareSide{body.A, body.B} {
			add(side.Tag + " — " + side.Title)
			for _, item := range side.Items {
				add("- " + item.Kind + " " + item.Text)
			}
		}
	case *ApprovalBlock:
		add(body.Prompt)
		add("Approve or request changes")
	}
	return strings.Join(lines, "\n")
}
