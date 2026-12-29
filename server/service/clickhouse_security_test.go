package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ifnodoraemon/openDataAnalysis/data"
)

type clickHouseRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f clickHouseRoundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// The connector uses custom credential headers, which net/http forwards by
// default on cross-host redirects. Neither credentials nor query bodies should
// be sent to another endpoint, even when both hosts use TLS.
func TestClickHouseRejectsRedirects(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			svc := &SourceService{}
			requests := 0
			svc.SetClickHouseHTTPTransport(clickHouseRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.Hostname() != "ch.example.com" {
					t.Errorf("unexpected redirected request to host %q", req.URL.Hostname())
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":[[1]]}`))}, nil
				}
				if req.Header.Get("X-ClickHouse-Key") != "test-password" {
					t.Fatal("configured endpoint did not receive credentials")
				}
				return &http.Response{
					StatusCode: status,
					Header:     http.Header{"Location": []string{"https://other.example.com/"}},
					Body:       io.NopCloser(strings.NewReader("redirect")),
				}, nil
			}))
			_, err := svc.execClickHouseJSONCompact(context.Background(), ClickHouseSourceConfig{
				Host: "ch.example.com", Port: 8443, TLSMode: "verify_identity", Username: "reader", DatabaseName: "analytics",
			}, "test-password", "SELECT 1", 5)
			if err == nil || !strings.Contains(err.Error(), "clickhouse HTTP") {
				t.Fatalf("expected redirect response to fail, got %v", err)
			}
			if requests != 1 {
				t.Fatalf("expected exactly one request to configured endpoint, got %d", requests)
			}
		})
	}
}

func TestClickHouseIdentifierEscapesBackslashesAndBackticks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ raw, want string }{
		{"plain", "`plain`"},
		{"one\\two", "`one\\\\two`"},
		{"a`b", "`a\\`b`"},
		{"a\\`b", "`a\\\\\\`b`"},
	} {
		got, err := quoteClickHouseIdentifier(tc.raw)
		if err != nil || got != tc.want {
			t.Fatalf("quoteClickHouseIdentifier(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
		sql, err := data.NormalizeReadOnlyQueryForDialect("SELECT * FROM `analytics`."+got, "clickhouse")
		if err != nil {
			t.Fatalf("normalize emitted identifier: %v", err)
		}
		refs, err := data.ExtractQueryTableRefsForDialect(sql, "clickhouse")
		if err != nil || len(refs) != 1 || len(refs[0].Parts) != 2 || refs[0].Parts[1] != tc.raw {
			t.Fatalf("rendered identifier did not round-trip through the allowlist parser: refs=%v err=%v", refs, err)
		}
	}
}
