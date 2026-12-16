package archview

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func serve(t *testing.T, query, data string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	Serve(w, httptest.NewRequest("GET", "/viewer?"+query, nil), []byte(data))
	for name, want := range map[string]string{
		"Content-Type":           "text/html; charset=utf-8",
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "no-referrer",
	} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("%s = %q", name, got)
		}
	}
	csp := w.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"sandbox", "default-src 'none'", "form-action 'none'", "base-uri 'none'", "frame-src 'none'", "connect-src 'none'", "script-src-attr 'none'"} {
		if !strings.Contains(csp, directive) {
			t.Errorf("missing %s in %q", directive, csp)
		}
	}
	if strings.Contains(csp, "allow-same-origin") || strings.Contains(csp, "script-src 'unsafe-inline'") {
		t.Fatalf("unsafe policy %q", csp)
	}
	return w
}

func fallback(t *testing.T, query, data string) {
	t.Helper()
	w := serve(t, query, data)
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'none'") || strings.Contains(csp, "allow-scripts") {
		t.Fatalf("unsafe fallback policy %q", csp)
	}
	if body := w.Body.String(); !strings.Contains(body, "Interactive Archify preview unavailable") || (data != "" && strings.Contains(body, data)) {
		t.Fatal("expected a labeled fallback without source")
	}
}

func TestUnknownRuntime(t *testing.T) {
	for _, src := range []string{"", "<!doctype html><body><script>parent.alert(1)</script></body>", `<!doctype html><script id="explainer-reader">alert(1)</script>`, "<!doctype html>\x00\xff</pre><img src=x>"} {
		fallback(t, "embed=1", src)
	}
}

var attacks = []string{
	`<meta http-equiv="ref&#114;esh" content="0;url=/other">`,
	`<meta/HTTP-EQUIV=refresh content=0;url=/other>`,
	`<svg><a xlink:href="//example.org"></a></svg>`,
	`<svg><animate attributeName="href" values="/next"></animate></svg>`,
	`<svg><set attributeName="href" to="/next"/></svg>`,
	`<span id="archify-source-evidence-dat&#97;">`, `<span id="archify-explainer-prepared">`,
	`<base href="/">`, `<iframe srcdoc="bad"></iframe>`, `<form action="/"></form>`,
	`<input formaction="/">`, `<img src="https://example.org/">`,
	`<a href="#panel" attributionsrc="/report">`, `<a href="#panel" ping="/report">`,
	`<link rel="preconnect" href="https://example.org">`, `<div onclick="alert(1)">`,
	`<script src="/x.js" integrity="sha256-abc"></script>`,
	`<script type="application/json" id="explainer-reader-words">"</script/><meta http-equiv=refresh>"</script>`,
}

// Exercise the markup filter independently of the runtime pins, including on
// CI machines where the upstream artifacts are intentionally absent.
func TestMarkup(t *testing.T) {
	for _, attack := range attacks {
		if page, _ := filter("<!doctype html><body>" + attack + "</body>"); page != "" {
			t.Errorf("accepted %s", attack)
		}
	}
	const doc = `<!doctype html><a class="credit" href="https://example.org" target="_blank">source</a><a href="#panel">jump</a>`
	if page, hash := filter(doc); page != `<!doctype html><a class="credit">source</a><a href="#panel">jump</a>` || hash != "" {
		t.Errorf("filtered page = %q, hash = %q", page, hash)
	}
	fallback(t, "embed=1", doc)
	linked := `<!doctype html><svg data-parent-href="other.html"><g data-node-drilldowns="[]"><a href="same.html">A</a><a HREF="&#106;avascript:alert(1)">B</a></g></svg>`
	if page, _ := filter(linked); page != `<!doctype html><svg><g><a>A</a><a>B</a></g></svg>` {
		t.Fatalf("linked diagram: %s", page)
	}
}

func TestInertContent(t *testing.T) {
	const doc = `<!doctype html><style>/* </STYLE/><meta http-equiv=refresh> */</style>` +
		`<div class="tool-menu export-menu"></div>` +
		`<script type="application/json" id="archify-explainer-prepared">{"html":"untrusted"}</script>` +
		`<script id="archify-source-evidence-data" type="application/json">{"href":"untrusted"}</script>`
	page, hash := filter(doc)
	if hash != "" || !strings.Contains(page, "<div inert ") || strings.Contains(page, "untrusted") || strings.Contains(page, "<meta") {
		t.Errorf("unexpected filtered content %q, hash %q", page, hash)
	}
}

// Set ARCHVIEW_EXPLAINER to an upstream-rendered page to exercise the packaged
// reader. Do not check third-party HTML or renderer code into this repository.
func TestRealArtifacts(t *testing.T) {
	for _, tc := range []struct{ name, path, hash string }{
		{"diagram", os.Getenv("ARCHIFY_TEST_HTML"), diagram},
		{"explainer", os.Getenv("ARCHVIEW_EXPLAINER"), explainer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.path == "" {
				t.Skip("no optional Archify fixture")
			}
			data, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			src := string(data)
			w := serve(t, "embed=1", src)
			csp := w.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, "sandbox allow-scripts;") || !strings.HasSuffix(csp, "script-src 'sha256-"+tc.hash+"'") || strings.Count(csp, "sha256-") != 1 {
				t.Fatalf("expected interactive view, got %s", csp)
			}
			page := w.Body.String()
			if strings.Contains(page, `href="https://`) || strings.Contains(page, `href="mailto:`) || strings.Contains(page, "get('embed')") {
				t.Error("retained external link or gallery bootstrap")
			}
			if tc.hash == diagram && (!strings.Contains(page, "Archify.view.zoomIn()") || !strings.Contains(page, `data-animation="trace"`)) {
				t.Error("missing zoom or animation")
			}
			if tc.hash == explainer && !strings.Contains(page, `{"preparedDiagrams":{"diagrams":{}}}`) {
				t.Error("nested content not isolated")
			}
			fallback(t, "embed=1&from=other.html", src)
			end := strings.LastIndex(src, "</script>")
			fallback(t, "embed=1", src[:end]+";alert(1)"+src[end:])
			for _, attack := range attacks {
				fallback(t, "embed=1", strings.Replace(src, "<body>", "<body>"+attack, 1))
			}
		})
	}
}
