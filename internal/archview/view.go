// Package archview serves an isolated view of an untrusted Archify artifact.
// The caller owns access control, size limits and verification of the original.
package archview

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Archify 3.3.5, SHA-256 of the inline script text, including whitespace.
// The first two come from assets/template.html. The last is the packaged
// EXPLAINER_PACKAGED_READER_JS (including its prefix), not bare reader.js.
// Review navigation and DOM sinks again before admitting any new runtime.
const (
	bootstrap = "2bHRpy6NCJnBMLP1uWLpzCNclUMg79W5Fzj8fNLlOAI="
	diagram   = "NiNb5McdHm9KBxit7j5gR2lVDAyO1JDfT3Uv5vwWggo="
	explainer = "Q5zlUeCEvB98o65jQFUDuZZqwyDYxJ55+jkTOnDr/EQ="
	isolation = "default-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'; frame-src 'none'; object-src 'none'; connect-src 'none'; worker-src 'none'; script-src-attr 'none'; sandbox"
)

// Serve writes a derived view, never raw artifact HTML. The HTTP sandbox also
// applies when the URL is opened outside Deck's sandboxed iframe.
func Serve(w http.ResponseWriter, r *http.Request, data []byte) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-DNS-Prefetch-Control", "off")
	h.Set("Permissions-Policy", "clipboard-read=(), clipboard-write=(), camera=(), microphone=(), geolocation=()")
	// The native reader can navigate to a sibling file via a 'from' query.
	if r.URL.RawQuery == "embed=1" && utf8.Valid(data) {
		if page, hash := filter(string(data)); hash == diagram || hash == explainer {
			h.Set("Content-Security-Policy", isolation+" allow-scripts; style-src 'unsafe-inline'; img-src data:; font-src data:; script-src 'sha256-"+hash+"'")
			io.WriteString(w, page)
			return
		}
	}
	h.Set("Content-Security-Policy", isolation+"; script-src 'none'")
	io.WriteString(w, `<!doctype html><meta charset="utf-8"><title>Archify preview unavailable</title><h1>Interactive Archify preview unavailable</h1><p>Unsupported runtime or unsafe content. Open the original trusted file in Archify to view it.</p>`)
}

// Accept only the generator's small markup language. In particular, no
// unquoted values, angle brackets inside attributes, foreignObject, SMIL,
// or raw-text elements other than the ones consumed below.
// A sandbox can still navigate its own frame, so CSP alone is insufficient.
const elements = " html head title body meta link style script div span header main footer nav aside section article h1 h2 h3 h4 p a strong em b i u small sup sub br hr code kbd pre q blockquote button input label details summary dialog ul ol li dl dt dd table thead tbody tr th td figure figcaption img svg desc defs g pattern marker path rect line polyline polygon circle ellipse text tspan image clipPath mask linearGradient radialGradient stop "

var (
	tagName   = regexp.MustCompile(`^/?[a-zA-Z][a-zA-Z0-9]*`)
	attribute = regexp.MustCompile(`^[ \t\n\r]+([a-zA-Z][a-zA-Z0-9-]*)(?:="([^"<>]*)")?`)
)

// filter returns an empty page for rejected markup. Only a complete runtime
// match authorizes emitting the result, even if the markup itself was valid.
func filter(src string) (string, string) {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	if !strings.HasPrefix(src, "<!DOCTYPE html>") && !strings.HasPrefix(src, "<!doctype html>") || strings.ContainsAny(src, "\x00\r") {
		return "", ""
	}
	src = src[len("<!doctype html>"):]
	var out strings.Builder
	out.WriteString("<!doctype html>")
	var runtime string
	for src != "" {
		text, rest, found := strings.Cut(src, "<")
		out.WriteString(text)
		if !found {
			break
		}
		if strings.HasPrefix(rest, "!--") {
			_, src, found = strings.Cut(rest[3:], "-->")
			if !found {
				return "", ""
			}
			continue
		}
		var tag string
		tag, src, found = strings.Cut(rest, ">")
		name := tagName.FindString(tag)
		if !found || name == "" || !strings.Contains(elements, " "+strings.TrimPrefix(name, "/")+" ") {
			return "", ""
		}
		if name != "script" && name != "style" {
			if !writeTag(&out, name, tag[len(name):]) {
				return "", ""
			}
			continue
		}
		var body string
		body, src, found = strings.Cut(src, "</"+name+">")
		if !found {
			return "", ""
		}
		if name == "style" {
			if tag != "style" && tag != `style id="archify-fonts"` {
				return "", ""
			}
			// Never let CSS form markup, even under foreign-content parsing.
			body = strings.ReplaceAll(body, "<", `\3c `)
		} else if tag == "script" || tag == `script id="explainer-reader"` {
			sum := sha256.Sum256([]byte(body))
			hash := base64.StdEncoding.EncodeToString(sum[:])
			switch {
			case tag == "script" && runtime == "" && hash == bootstrap:
				// Its embed=1 gallery mode disables zoom, motion and the toolbar.
				// The main reader independently initializes the theme.
				runtime = bootstrap
				continue
			case tag == "script" && runtime == bootstrap && hash == diagram,
				tag != "script" && runtime == "" && hash == explainer:
				runtime = hash
			default:
				return "", ""
			}
		} else {
			if strings.Contains(body, "<") || !json.Valid([]byte(body)) {
				return "", ""
			}
			switch tag {
			case `script type="application/json" id="archify-software-notices"`,
				`script id="archify-i18n-data" type="application/json"`,
				`script id="archify-explanations-data" type="application/json"`,
				`script id="archify-payloads-data" type="application/json"`,
				`script type="application/json" id="explainer-manifest"`,
				`script type="application/json" id="explainer-reader-words"`:
			case `script id="archify-source-evidence-data" type="application/json"`:
				// The diagram reader turns these records into live links.
				continue
			case `script type="application/json" id="archify-explainer-prepared"`:
				// Do not give the reader nested HTML to inflate into srcdoc.
				body = `{"preparedDiagrams":{"diagrams":{}}}`
			default:
				return "", ""
			}
		}
		out.WriteString("<" + tag + ">")
		out.WriteString(body)
		out.WriteString("</" + name + ">")
	}
	return out.String(), runtime
}

func writeTag(out *strings.Builder, name, rest string) bool {
	if strings.HasPrefix(name, "/") {
		if rest != "" {
			return false
		}
		out.WriteString("<" + name + ">")
		return true
	}
	if name == "link" {
		// Drop the explainer's data favicon. No resource hints or stylesheets.
		return strings.HasPrefix(rest, ` rel="icon" type="image/svg+xml" href="data:image/svg+xml,`)
	}
	if name == "body" {
		out.WriteString(`<style>.export-wrap,.export-menu,[data-open-diagram]{display:none!important}</style>`)
	}
	out.WriteString("<" + name)
	for {
		attr := attribute.FindStringSubmatch(rest)
		if attr == nil {
			break
		}
		rest = rest[len(attr[0]):]
		key, value := strings.ToLower(attr[1]), attr[2]
		if strings.HasPrefix(key, "on") {
			return false
		}
		switch key {
		case "http-equiv", "srcdoc", "srcset", "ping", "attributionsrc", "action", "formaction", "integrity":
			return false
		case "data-parent-href", "data-node-drilldowns", "data-archify-drilldown", "data-archify-authored-href":
			// Preserve diagram geometry, but never navigate to another file.
			continue
		case "id":
			// Prevent other elements impersonating the suppressed JSON blocks.
			if strings.Contains(value, "&") || value == "archify-source-evidence-data" || value == "archify-explainer-prepared" {
				return false
			}
		case "class":
			// The explainer's export menu uses a temporary measurement frame.
			// Disable activation independently of our rules hiding the menu.
			for _, class := range strings.Fields(html.UnescapeString(value)) {
				if class == "export-menu" {
					out.WriteString(" inert")
				}
			}
		case "target":
			continue
		case "src", "href":
			switch {
			case name == "a" && key == "href" && strings.HasPrefix(value, "#"):
			case name == "a" && key == "href":
				// Keep upstream credits and source labels as inert text.
				continue
			case (name == "image" && key == "href" || name == "img" && key == "src") && strings.HasPrefix(value, "data:image/"):
			default:
				return false
			}
		}
		out.WriteString(attr[0])
	}
	rest = strings.TrimSpace(rest)
	if rest != "" && rest != "/" {
		return false
	}
	out.WriteString(rest + ">")
	return true
}
