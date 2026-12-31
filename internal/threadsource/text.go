package threadsource

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxText = 16 << 10
	inCode  = "[code]" // stands where an inline command or expression was
)

var (
	// Shapes of secrets and personal data. A match leaves out the whole message.
	private = regexp.MustCompile(`(?i)-----BEGIN |` +
		`\b(?:sk|pk|rk)[-_][a-z0-9_-]{8,}|\bgh[pousr]_[a-z0-9]{10,}|\bgithub_pat_|\bglpat-|\bxox[a-z]-|\bhf_[a-z0-9]{10,}|\bnpm_[a-z0-9]{10,}|` +
		`\b(?:AKIA|ASIA)[A-Z0-9]{12,}|\bAIza[a-z0-9_-]{20,}|\beyJ[a-z0-9_-]{8,}\.|\bbearer\s+[a-z0-9._~+/-]{8,}|` +
		`\b(?:\w+_)?(?:password|passwd|passphrase|passcode|pin|secret|token|api[ _-]?key|access[ _-]?key|private[ _-]?key|credentials?)\b["'*\x60]*\s*[:=]\s*\S|` +
		`\b(?:password|passphrase|passcode|pin|combination)\s+(?:is|was)\s|\b(?:secret|token|key)\s+(?:is|was)\s+\S*\d|` +
		`\b(?:locker|account|card|passport|licen[cs]e|routing|door|gate|alarm|security)\s+(?:number|code|combination)\s*(?:is|was|:|=)|` +
		`://[^/\s]*@|[?&][a-z_-]*(?:token|key|sig|signature|secret|auth|code)=|` +
		`[a-z0-9._%+-]+@[a-z0-9-]+\.[a-z]|` + // email
		`\b\d{3}-\d{2}-\d{4}\b|(?:\+\d{1,3}[ .-]?)?\(?\b\d{3}\)?[ .-]\d{3}[ .-]\d{4}\b|\b(?:\d[ -]?){12,18}\d\b`)
	word = regexp.MustCompile(`[A-Za-z0-9+_=-]{24,}`)
	// The name of a dated document: a real date, then only short lowercase words.
	// Without the date, such words are not taken for a generated value either.
	dated = regexp.MustCompile(`^20\d\d-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:-[a-z]{1,14}){2,8}$`)

	// Lines that are not the speaker's own prose: fences, quotes, shell prompts,
	// slash commands, data, app directives, and instructions passed on.
	foreign = regexp.MustCompile("(?im)^[ \\t]*(?:(?:[-*+]|\\d+[.)])[ \\t]+)*(?:`{3}|~{3}|>|[$%❯][ \\t]+\\S|![a-z]|/[a-z][a-z-]*(?:[ \\t]|$)|[\\[{][ \\t]*[\"{]|::[a-z]|" +
		`#+ (?:AGENTS|CLAUDE)\.md\b|` +
		`you are (?:an?|the) [\w -]*\b(?:agent|subagent|assistant|implementer|reviewer|worker)\b|dispatched [\w -]*:|` +
		`(?:fwd|forwarded|relayed)\b|(?:message|instructions?|prompt|note|reply|request) from\b|on behalf of\b|\[?from[ :][^\n]*\b(?:agent|lead|reviewer)\b[^\n]*[\]:])`)
	tag   = regexp.MustCompile(`(?m)<[/!?A-Za-z][^<>]*>|^\s*<[A-Za-z_]`)
	list  = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s`)
	link  = regexp.MustCompile(`\[([^\[\]\n]+)\]\((?:<[^<>\n]+>|[^()<>\s]+)\)`)
	name  = regexp.MustCompile(`^[\w.][\w.:#+@-]*(?:/[\w.:#+@-]+)*/?$`)
	local = regexp.MustCompile(`(?:^|[^\w.])(?:~/|file:/|/(?:Users|home|root|private|var|tmp|etc|opt|usr|mnt|Volumes|Library)\b)`)

	// Quotes, after apostrophes are gone and all single marks are the same.
	apostrophe = regexp.MustCompile("([\\p{L}\\p{N}])['’](\\p{L})|([`\\])*_\"”])['’](s)\\b|([sS][`\\])*_]+)['’](\\s)")
	oneMark    = strings.NewReplacer("‘", "'", "’", "'")
	quote      = regexp.MustCompile(`"[^"]*"|“[^“”]*”|(?:\B|_)'[^\s'](?:[^']*[^\s'])?'`)
	quoteEnd   = regexp.MustCompile(`["“”]|(?:\B|_)'`) // any mark that is not right after a word
	clause     = regexp.MustCompile(`[,.;:!?\n]`)
	control    = `(?:button|tab|menu|label|field|link|checkbox|toggle|switch|heading|column|dialog|setting|option|icon|screen|page|panel|badge)`
	before     = regexp.MustCompile(`(?i)\b(?:click|tap|press|select|choose|open|` + control + `(?:[ \t]+(?:called|named|labell?ed|titled))?)[ \t]+(?:the[ \t]+)?[*_]*$`)
	after      = regexp.MustCompile(`(?i)^[*_]*[ \t]+` + control + `s?\b`)
)

// prose returns a message only as a whole, because a part could lose what
// qualified it. Two things are changed in what it returns: a link becomes its
// label, and inline code that is more than one plain name becomes a visible
// marker.
func prose(text string) (string, bool) {
	if len(text) > maxText || !utf8.ValidString(text) || strings.ContainsFunc(text, unsafe) || private.MatchString(text) ||
		foreign.MatchString(text) || indented(text) || strings.Contains(text, "``") || strings.Contains(text, "\\`") || strings.Contains(text, "![") {
		return "", false
	}
	text = link.ReplaceAllString(text, "$1")
	if secret(text) { // a link target is not returned, so only known shapes matter there
		return "", false
	}
	parts := strings.Split(text, "`")
	if len(parts)%2 == 0 { // no telling where code starts and ends
		return "", false
	}
	var out strings.Builder
	for i, p := range parts {
		switch {
		case i%2 == 0:
			out.WriteString(p)
		case strings.Contains(p, "\n"):
			return "", false
		case name.MatchString(p):
			out.WriteString("`" + p + "`")
		default:
			out.WriteString(inCode)
		}
	}
	text = strings.TrimSpace(out.String())
	if tag.MatchString(text) || local.MatchString(text) || quotes(text) ||
		!strings.ContainsFunc(strings.ReplaceAll(text, inCode, ""), func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return "", false
	}
	return text, true
}

// unsafe finds characters that can hide or reorder text, and damaged ones. A
// joiner is part of ordinary emoji.
func unsafe(r rune) bool {
	return r != '\n' && r != '\t' && r != '\u200d' && (r == utf8.RuneError || unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co))
}

func secret(text string) bool {
	if private.MatchString(text) {
		return true
	}
	for _, w := range word.FindAllString(text, -1) { // long and mixed, like a generated value
		if dated.MatchString(w) {
			continue
		}
		digit := strings.ContainsAny(w, "0123456789")
		upper, lower := strings.ToLower(w) != w, strings.ToUpper(w) != w
		if digit && (upper && lower || len(w) >= 32 && (upper || lower)) {
			return true
		}
	}
	return false
}

// indented finds an indented code block. Below a list item, the same
// indentation is only the rest of the list.
func indented(text string) bool {
	inList := false
	for line := range strings.Lines(text) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		deep := strings.HasPrefix(line, "    ") || strings.HasPrefix(strings.TrimLeft(line, " "), "\t")
		if deep && !inList {
			return true
		}
		if line[0] != ' ' && line[0] != '\t' || list.MatchString(line) {
			inList = list.MatchString(line)
		}
	}
	return false
}

// quotes finds somebody's quoted words. Only a short label may stay, and only
// right next to a word that makes it part of a screen, as in: the "Save" button.
func quotes(text string) bool {
	text = oneMark.Replace(apostrophe.ReplaceAllString(text, "$1$2$3$4$5$6"))
	for _, at := range quote.FindAllStringIndex(text, -1) {
		q := text[at[0]:at[1]]
		if len(strings.Fields(q)) > 3 || clause.MatchString(q) || !before.MatchString(text[max(0, at[0]-64):at[0]]) && !after.MatchString(text[at[1]:]) {
			return true
		}
	}
	return quoteEnd.MatchString(quote.ReplaceAllString(text, ""))
}
