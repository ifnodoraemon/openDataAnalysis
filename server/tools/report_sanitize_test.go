package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/config"
)

type sanitizeCase struct {
	Name           string   `json:"name"`
	Input          string   `json:"input"`
	MustContain    []string `json:"must_contain"`
	MustNotContain []string `json:"must_not_contain"`
}

type sanitizeCorpus struct {
	Cases []sanitizeCase `json:"cases"`
}

func loadSanitizeCorpus(t *testing.T) []sanitizeCase {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "report-sanitize-cases.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read shared sanitizer corpus: %v", err)
	}
	var corpus sanitizeCorpus
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatalf("decode shared sanitizer corpus: %v", err)
	}
	if len(corpus.Cases) == 0 {
		t.Fatal("shared sanitizer corpus is empty")
	}
	return corpus.Cases
}

// TestSanitizeReportHTMLSharedCorpus keeps this implementation aligned with
// client/src/utils/sanitize.js: both assert the same properties from
// testdata/report-sanitize-cases.json.
func TestSanitizeReportHTMLSharedCorpus(t *testing.T) {
	for _, tc := range loadSanitizeCorpus(t) {
		t.Run(tc.Name, func(t *testing.T) {
			got := SanitizeReportHTML(tc.Input)
			for _, want := range tc.MustContain {
				if !strings.Contains(got, want) {
					t.Errorf("output must contain %q, got:\n%s", want, got)
				}
			}
			for _, unwanted := range tc.MustNotContain {
				if strings.Contains(got, unwanted) {
					t.Errorf("output must not contain %q, got:\n%s", unwanted, got)
				}
			}
		})
	}
}

func TestSanitizeReportHTMLKeepsTrustedReportScaffolding(t *testing.T) {
	source := `<!DOCTYPE html>
<html>
<head>
<meta charset="UTF-8">
<title>报告</title>
<link rel="stylesheet" href="/assets/katex/katex.min.css">
<style>.report-block-wrapper { margin: 0 }</style>
<script id="oda-echarts-loader" src="/assets/echarts.min.js"></script>
</head>
<body class="report-body">
<div class="report-block-wrapper" data-block-id="blk_1" data-block-kind="markdown">
  <div class="chart-box" data-chart-id="cht_1" data-chart-option="{&quot;series&quot;:[]}" style="height:400px"></div>
</div>
<script id="oda-chart-runtime" src="/oda-chart-runtime.js"></script>
</body>
</html>`
	got := SanitizeReportHTML(source)
	for _, want := range []string{
		`id="oda-echarts-loader"`,
		`src="/assets/echarts.min.js"`,
		`id="oda-chart-runtime"`,
		`src="/oda-chart-runtime.js"`,
		`href="/assets/katex/katex.min.css"`,
		`data-block-id="blk_1"`,
		`data-chart-option`,
		`class="report-body"`,
		`.report-block-wrapper`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("trusted scaffolding %q was stripped:\n%s", want, got)
		}
	}
}

// TestSanitizeReportHTMLIsIdempotent guards the double-sanitize path: the server
// sanitizes before sending, and the client sanitizes again on arrival.
func TestSanitizeReportHTMLIsIdempotent(t *testing.T) {
	source := `<!DOCTYPE html><html><head><style>@import url('https://fonts.example/x.css'); .a{color:red}</style>
<script id="oda-echarts-loader" src="/assets/echarts.min.js"></script></head>
<body class="b"><div class="chart-box" data-chart-id="c" data-chart-option="{}" style="height:400px">x</div>
<a href="/x" onclick="bad()">l</a><script>alert(1)</script></body></html>`
	once := SanitizeReportHTML(source)
	twice := SanitizeReportHTML(once)
	if once != twice {
		t.Fatalf("sanitizer is not idempotent:\nfirst:\n%s\nsecond:\n%s", once, twice)
	}
}

func TestSanitizeReportHTMLDropsUnparseableInput(t *testing.T) {
	// Not a hard parser failure in practice, but the contract matters: the
	// sanitizer must never hand back content it could not reason about.
	if got := SanitizeReportHTML(""); got != "" {
		t.Fatalf("expected empty output for empty input, got %q", got)
	}
}

func TestRenderReportHTMLIsSanitizable(t *testing.T) {
	state := &ReportState{
		Blocks: []ReportBlock{
			{ID: "blk_1", Kind: "markdown", Title: "结论", Content: "## 结论\n\n文本 **加粗**。"},
			{ID: "blk_2", Kind: "html", Title: "片段", Content: `<div onclick="x()">不安全</div><script>alert(1)</script>`},
		},
		Charts: []ChartData{{ID: "cht_1", Option: json.RawMessage(`{"series":[{"type":"bar","data":[1,2]}]}`), Width: "100%", Height: "400px"}},
	}
	state.FinalTitle = "测试报告"
	html := SanitizeReportHTML(RenderReportHTML("测试报告", "", state))
	if html == "" {
		t.Fatal("sanitizing a rendered report produced empty output")
	}
	for _, unwanted := range []string{"alert(1)", "onclick=", "x()"} {
		if strings.Contains(html, unwanted) {
			t.Errorf("rendered report leaked %q after sanitizing", unwanted)
		}
	}
	if !strings.Contains(html, "<h2") {
		t.Error("markdown heading was lost while sanitizing")
	}
}

func TestSanitizeReportHTMLConfiguredEchartsURL(t *testing.T) {
	prevCfg := config.Cfg
	config.Cfg = &config.Config{ReportEchartsUrl: "/vendor/custom-echarts.min.js"}
	t.Cleanup(func() { config.Cfg = prevCfg })

	source := `<!DOCTYPE html><html><head>
<script id="oda-echarts-loader" src="/vendor/custom-echarts.min.js"></script>
<script id="oda-chart-runtime" src="/oda-chart-runtime.js"></script>
</head><body></body></html>`
	got := SanitizeReportHTML(source)
	if !strings.Contains(got, `src="/vendor/custom-echarts.min.js"`) {
		t.Fatalf("expected configured ReportEchartsUrl script to survive, got:\n%s", got)
	}
	if !strings.Contains(got, `src="/oda-chart-runtime.js"`) {
		t.Fatalf("expected runtime script to survive, got:\n%s", got)
	}

	mismatch := `<!DOCTYPE html><html><head><script id="oda-echarts-loader" src="/assets/echarts.min.js"></script></head><body></body></html>`
	if gotMismatch := SanitizeReportHTML(mismatch); strings.Contains(gotMismatch, "/assets/echarts.min.js") {
		t.Fatalf("expected non-matching echarts script src to be dropped, got:\n%s", gotMismatch)
	}
}

func TestSanitizeReportHTMLStyleMXSSAndCSSBypass(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		input          string
		mustContain    []string
		mustNotContain []string
	}{
		{
			name:           "whitespace and mixed-case closing style formed after url removal",
			input:          `<html><head><style></url(x) < / sTyLe ><img src=x onerror=alert(1)></style></head><body><p>ok</p></body></html>`,
			mustContain:    []string{"<p>ok</p>"},
			mustNotContain: []string{"sTyLe", "onerror", "<img", "alert(1)"},
		},
		{
			name:           "escaped closing style tag in style element",
			input:          `<html><head><style>\3c/style><img src=x onerror=alert(1)></style></head><body><p>ok</p></body></html>`,
			mustContain:    []string{"<p>ok</p>"},
			mustNotContain: []string{"onerror", "<img", "alert(1)"},
		},
		{
			name:           "css comments and hex escapes around url and expression",
			input:          `<html><head><style>.a{background:u/*x*/rl(https://evil.example/a.png);color:red}.b{background:\75rl(https://evil.example/b.png)}.c{width:ex/*x*/pression(alert(1))}.d{width:\65xpression(alert(2))}</style></head><body></body></html>`,
			mustContain:    []string{"color:red"},
			mustNotContain: []string{"url(", "evil.example", "expression(", "alert("},
		},
		{
			name:           "inline style obfuscation via comments and hex escapes",
			input:          `<html><body><div style="background:u/*x*/rl(https://evil.example/a.png)">a</div><div style="background:\75rl(https://evil.example/b.png)">b</div></body></html>`,
			mustContain:    []string{"<div>a</div>", "<div>b</div>"},
			mustNotContain: []string{"style=", "evil.example", "url("},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeReportHTML(tc.input)
			for _, want := range tc.mustContain {
				if !strings.Contains(got, want) {
					t.Errorf("expected output to contain %q, got:\n%s", want, got)
				}
			}
			for _, bad := range tc.mustNotContain {
				if strings.Contains(got, bad) {
					t.Errorf("expected output not to contain %q, got:\n%s", bad, got)
				}
			}
		})
	}
}

func TestSanitizeReportHTMLMetaViewportAndMultiClass(t *testing.T) {
	t.Parallel()

	source := `<!DOCTYPE html><html><head>
<meta name="viewport" content="width=device-width, initial-scale=1.0">
</head><body class="report-body dark-mode bad!class">
<div class="card highlighted evil:class" content="strip-me">ok</div>
</body></html>`
	got := SanitizeReportHTML(source)
	if !strings.Contains(got, `content="width=device-width, initial-scale=1.0"`) {
		t.Fatalf("expected meta viewport content to survive, got:\n%s", got)
	}
	if strings.Contains(got, `strip-me`) {
		t.Fatalf("expected non-meta content attribute to be stripped, got:\n%s", got)
	}
	if !strings.Contains(got, `class="report-body dark-mode"`) {
		t.Fatalf("expected multi-class on body to be preserved with spaces, got:\n%s", got)
	}
	if !strings.Contains(got, `class="card highlighted"`) {
		t.Fatalf("expected multi-class on div to be preserved with spaces, got:\n%s", got)
	}
}

func TestSanitizeReportHTMLRestrictsLocalURLsAndAllowsSafeDataImages(t *testing.T) {
	t.Parallel()

	source := `<!DOCTYPE html><html><head>
<link rel="stylesheet" href="/assets/katex/katex.min.css">
<link rel="stylesheet" href="/etc/passwd">
<link rel="preload" href="/assets/secret.js">
</head><body>
<a href="/api/files/file_1">download</a>
<a href="/etc/passwd">sys</a>
<a href="/api/runs/1">api</a>
<a href="/assets/../etc/passwd">trav</a>
<a href="#section-1">jump</a>
<img src="data:image/png;base64,aGVsbG8=">
<img src="data:image/jpeg;base64,aGVsbG8=">
<img src="data:image/gif;base64,aGVsbG8=">
<img src="data:image/webp;base64,aGVsbG8=">
<img src="data:image/svg+xml;base64,PHN2Zz4=">
</body></html>`
	got := SanitizeReportHTML(source)
	for _, want := range []string{
		`href="/assets/katex/katex.min.css"`,
		`href="/api/files/file_1"`,
		`href="#section-1"`,
		`src="data:image/png;base64,aGVsbG8="`,
		`src="data:image/jpeg;base64,aGVsbG8="`,
		`src="data:image/gif;base64,aGVsbG8="`,
		`src="data:image/webp;base64,aGVsbG8="`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q to survive, got:\n%s", want, got)
		}
	}
	for _, bad := range []string{
		`/etc/passwd`,
		`/api/runs/1`,
		`secret.js`,
		`data:image/svg+xml`,
	} {
		if strings.Contains(got, bad) {
			t.Errorf("expected %q to be stripped, got:\n%s", bad, got)
		}
	}
}

func TestSanitizeExportHTMLStrictPolicy(t *testing.T) {
	t.Parallel()

	source := `<!DOCTYPE html><html><head>
<link rel="stylesheet" href="/assets/report.css">
<style>@import url('https://evil.example/a.css'); .ok{color:#111;background:u/*x*/rl(https://evil.example/b.png);}</style>
<script id="oda-echarts-loader" src="/assets/echarts.min.js"></script>
</head><body>
<iframe src="https://evil.example/f"></iframe>
<svg onload="alert(1)"><circle/></svg>
<object data="https://evil.example/o"></object>
<embed src="https://evil.example/e">
<audio src="https://evil.example/a.mp3"></audio>
<video src="https://evil.example/v.mp4"></video>
<img src="data:image/png;base64,aGVsbG8=">
<img src="data:image/jpeg;base64,aGVsbG8=">
<img src="data:image/gif;base64,aGVsbG8=">
<img src="data:image/svg+xml;base64,PHN2Zz4=">
<img src="&#102;ile:///etc/passwd">
<a href="/etc/passwd">local</a>
<a href="https://example.com/docs">docs</a>
<p>report body</p>
</body></html>`
	got := SanitizeExportHTML(source)
	for _, want := range []string{
		`.ok{color:#111;background:;}`,
		`src="data:image/png;base64,aGVsbG8="`,
		`src="data:image/jpeg;base64,aGVsbG8="`,
		`href="https://example.com/docs"`,
		`<p>report body</p>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected export HTML to contain %q, got:\n%s", want, got)
		}
	}
	for _, bad := range []string{
		`<script`, `<link`, `<iframe`, `<svg`, `<object`, `<embed`, `<audio`, `<video`,
		`@import`, `url(`, `evil.example`, `/assets/`, `data:image/gif`, `data:image/svg+xml`,
		`file:///etc/passwd`, `/etc/passwd`, `onload=`,
	} {
		if strings.Contains(strings.ToLower(got), strings.ToLower(bad)) {
			t.Errorf("expected export HTML to strip %q, got:\n%s", bad, got)
		}
	}
}
