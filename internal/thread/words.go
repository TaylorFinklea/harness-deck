package thread

import (
	"strings"
	"unicode"
)

var filler = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the and or but to of for in on at by with from into it its is are was were be been this that these those there
		i you we me my your our us he she they them can could would should shall will may might must do does did done have has had want need please
		now tonight today tomorrow later again ask go ahead yes no ok okay not dont hold wait stop pause approve approved decide whether start started leave alone
		before after until when what which who how still just then so if as up out about both all any new old next more longer`) {
		filler[w] = true
	}
}

// stem cuts one lower-case word to a rough stem.
func stem(w string) string {
	for _, end := range []string{"ing", "ed", "ic", "es", "s", "e"} {
		if cut := strings.TrimSuffix(w, end); cut != w && len(cut) >= 3 {
			return cut
		}
	}
	return w
}

// words are the words a sentence is about, in order, as stems.
func words(s string) (out []string) {
	for _, w := range strings.FieldsFunc(strings.ToLower(strings.NewReplacer("'", "", "’", "").Replace(s)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if filler[w] || w == "am" || w == "pm" || strings.Trim(w, "0123456789") == "" {
			continue
		}
		if w = stem(w); !filler[w] {
			out = append(out, w)
		}
	}
	return out
}

func topic(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range words(s) {
		out[w] = true
	}
	return out
}

// shared counts the topic words two sentences have in common, and says whether
// that is more than half of the shorter one. Two sentences about a “test phone”
// and a “test Mac” share a word and not a topic.
func shared(a, b string) (int, bool) {
	x, y := topic(a), topic(b)
	n := 0
	for w := range x {
		if y[w] {
			n++
		}
	}
	return n, n > 0 && 2*n > min(len(x), len(y))
}
