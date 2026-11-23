package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestSanitizeExportHTMLRemovesActiveContentAndRemoteResources(t *testing.T) {
	t.Parallel()

	input := `<html><body>
	<script>alert(1)</script>
	<iframe src="https://evil.example/x"></iframe>
	<img src="https://evil.example/a.png" onerror="alert(2)">
	<a href="javascript:alert(3)" onclick="alert(4)">bad</a>
	<p>safe text</p>
	</body></html>`

	out := sanitizeExportHTML(input)
	lower := strings.ToLower(out)

	badFragments := []string{
		"<script",
		"<iframe",
		"onerror=",
		"onclick=",
		"https://evil.example",
		"javascript:",
	}
	for _, frag := range badFragments {
		if strings.Contains(lower, strings.ToLower(frag)) {
			t.Fatalf("expected sanitized export html to drop %q, got: %s", frag, out)
		}
	}
	if !strings.Contains(out, "safe text") {
		t.Fatalf("expected safe text to remain, got: %s", out)
	}
}

func TestSanitizeExportHTMLPreservesSafeDataImage(t *testing.T) {
	t.Parallel()

	input := `<html><body>
	<img src="data:image/png;base64,aGVsbG8=">
	<img src="data:text/html;base64,PHNjcmlwdD5iYWQoKTwvc2NyaXB0Pg==">
	</body></html>`

	out := sanitizeExportHTML(input)

	if !strings.Contains(out, `src="data:image/png;base64,aGVsbG8="`) {
		t.Fatalf("expected safe data image to remain, got: %s", out)
	}
	if strings.Contains(strings.ToLower(out), "data:text/html") {
		t.Fatalf("expected non-image data URL to be stripped, got: %s", out)
	}
}

func TestSanitizeExportHTMLBlocksEntityEncodedAndMediaVectors(t *testing.T) {
	t.Parallel()

	input := `<html><head>
	<link rel="stylesheet" href="https://evil.example/x.css">
	<style>@import url('https://evil.example/y.css'); body{background:u/*x*/rl(https://evil.example/z.png)}</style>
	</head><body>
	<svg onload="alert(1)"><circle/></svg>
	<audio src="/etc/passwd"></audio>
	<video src="https://evil.example/v.mp4"></video>
	<object data="/etc/passwd"></object>
	<embed src="/etc/passwd">
	<img src="&#102;ile:///etc/passwd">
	<img src="data:image/jpeg;base64,/9j/4AAQ">
	<img src="data:image/svg+xml;base64,PHN2Zz4=">
	<a href="/etc/passwd">bad local</a>
	</body></html>`

	out := sanitizeExportHTML(input)
	lower := strings.ToLower(out)
	for _, bad := range []string{
		"<link", "<svg", "<audio", "<video", "<object", "<embed",
		"@import", "url(", "evil.example", "file:///etc/passwd", "/etc/passwd", "data:image/svg+xml",
	} {
		if strings.Contains(lower, bad) {
			t.Fatalf("expected sanitized export html to drop %q, got: %s", bad, out)
		}
	}
	if !strings.Contains(out, `src="data:image/jpeg;base64,/9j/4AAQ"`) {
		t.Fatalf("expected jpeg data image to survive, got: %s", out)
	}
}

func TestRegisterReportExportRoutesAllowsRequestsAboveDefaultAPILimit(t *testing.T) {
	t.Parallel()

	r := chi.NewRouter()
	RegisterReportExportRoutes(r)

	req := httptest.NewRequest(http.MethodPost, "/api/report-exports/docx", strings.NewReader(strings.Repeat("x", (1<<20)+1)))
	rr := httptest.NewRecorder()

	r.ServeHTTP(rr, req)

	if rr.Code == http.StatusRequestEntityTooLarge {
		t.Fatalf("expected DOCX export route not to inherit 1MB API body limit, got status %d", rr.Code)
	}
}

func TestRegisterReportExportRoutesRejectsRequestsAboveExportLimit(t *testing.T) {
	t.Parallel()

	r := chi.NewRouter()
	RegisterReportExportRoutes(r)

	req := httptest.NewRequest(http.MethodPost, "/api/report-exports/docx", io.NopCloser(strings.NewReader("x")))
	req.ContentLength = ReportExportMaxBodyBytes + 1
	rr := httptest.NewRecorder()

	r.ServeHTTP(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected DOCX export route to enforce export body limit, got status %d", rr.Code)
	}
}
