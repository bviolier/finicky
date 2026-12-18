package shorturl

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

type panicTransport struct {
	calls atomic.Int32
}

func (p *panicTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	p.calls.Add(1)
	return nil, errors.New("unexpected network call for " + req.URL.String())
}

func TestIsDomainMatch_BoundaryRegression(t *testing.T) {
	cases := []struct {
		host   string
		domain string
		want   bool
	}{
		{"t.co", "t.co", true},
		{"sub.t.co", "t.co", true},
		{"a.b.t.co", "t.co", true},
		// False positives that previously matched strings.HasSuffix:
		{"chat.co", "t.co", false},
		{"project.co", "t.co", false},
		{"test.co", "t.co", false},
		{"account.co", "t.co", false},
		{"cloud.to", "d.to", false},
		{"send.to", "d.to", false},
		{"flow.ly", "ow.ly", false},
		{"notbit.ly", "bit.ly", false},
		{"osaka.ms", "aka.ms", false},
		{"", "t.co", false},
	}

	for _, tc := range cases {
		if got := isDomainMatch(tc.host, tc.domain); got != tc.want {
			t.Errorf("isDomainMatch(%q, %q) = %v, want %v", tc.host, tc.domain, got, tc.want)
		}
	}
}

func TestResolveURL_NoNetworkForNonShortenersAndFalsePositives(t *testing.T) {
	pt := &panicTransport{}
	urls := []string{
		"https://example.com/path",
		"https://chat.co/room/123",
		"https://project.co/task",
		"https://cloud.to/files",
		"https://flow.ly/dashboard",
		"https://notbit.ly/abc",
		"https://osaka.ms/info",
		"https://github.com/johnste/finicky",
	}

	for _, u := range urls {
		got, err := resolveURLWithTransport(u, nil, pt, 200*time.Millisecond)
		if err != nil {
			t.Errorf("resolve(%q) unexpected error: %v", u, err)
		}
		if got != u {
			t.Errorf("resolve(%q) = %q, want unchanged", u, got)
		}
	}
	if calls := pt.calls.Load(); calls != 0 {
		t.Fatalf("expected 0 network calls for non-shorteners, got %d", calls)
	}
}

func TestResolveURL_OutlookSafelinksUnwrappedLocallyWithoutNetwork(t *testing.T) {
	pt := &panicTransport{}
	target := "https://github.com/johnste/finicky/pull/123?tab=files#diff"
	safelink := "https://eur01.safelinks.protection.outlook.com/?url=" + url.QueryEscape(target) + "&data=abc"

	got, err := resolveURLWithTransport(safelink, nil, pt, 200*time.Millisecond)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != target {
		t.Errorf("got %q, want %q", got, target)
	}
	if calls := pt.calls.Load(); calls != 0 {
		t.Fatalf("expected 0 network calls for Outlook SafeLinks, got %d", calls)
	}
}

func TestResolveURL_OutlookSafelinksRejectsNonHTTPTarget(t *testing.T) {
	pt := &panicTransport{}
	safelink := "https://nam01.safelinks.protection.outlook.com/?url=" + url.QueryEscape("javascript:alert(1)")

	// Should NOT unwrap javascript: scheme; falls through to transport (which errors safely and returns original).
	got, _ := resolveURLWithTransport(safelink, nil, pt, 200*time.Millisecond)
	if got != safelink {
		t.Errorf("got %q, want original safelink %q", got, safelink)
	}
}

func TestResolveURL_EmptyDomainsDisablesNetworkResolution(t *testing.T) {
	pt := &panicTransport{}
	u := "https://bit.ly/3xyz"
	got, err := resolveURLWithTransport(u, []string{}, pt, 200*time.Millisecond)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != u {
		t.Errorf("got %q, want %q", got, u)
	}
	if calls := pt.calls.Load(); calls != 0 {
		t.Fatalf("expected 0 network calls when urlShorteners is [], got %d", calls)
	}
}

func TestResolveURL_HEADRedirectSuccessSingleChain(t *testing.T) {
	var headCalls, getCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			headCalls.Add(1)
		} else if r.Method == http.MethodGet {
			getCalls.Add(1)
		}
		switch r.URL.Path {
		case "/short":
			http.Redirect(w, r, "/final?ok=1", http.StatusFound)
		case "/final":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	parsed, _ := url.Parse(srv.URL)
	got, err := resolveURLWithTransport(srv.URL+"/short", []string{parsed.Hostname()}, srv.Client().Transport, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := srv.URL + "/final?ok=1"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if getCalls.Load() != 0 {
		t.Errorf("expected 0 GET requests when HEAD succeeded, got %d", getCalls.Load())
	}
	if headCalls.Load() != 2 {
		t.Errorf("expected 2 HEAD requests (short -> final), got %d", headCalls.Load())
	}
}

func TestResolveURL_HEAD405FallsBackToGET(t *testing.T) {
	var headCalls, getCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			headCalls.Add(1)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		getCalls.Add(1)
		if r.URL.Path == "/short" {
			http.Redirect(w, r, "/dest", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	parsed, _ := url.Parse(srv.URL)
	got, err := resolveURLWithTransport(srv.URL+"/short", []string{parsed.Hostname()}, srv.Client().Transport, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := srv.URL + "/dest"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if headCalls.Load() != 1 || getCalls.Load() != 2 {
		t.Errorf("expected 1 HEAD and 2 GETs, got head=%d get=%d", headCalls.Load(), getCalls.Load())
	}
}

func TestResolveURL_AuthWallAfterRedirectDoesNotRetryWithGET(t *testing.T) {
	var getCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			getCalls.Add(1)
		}
		if r.URL.Path == "/short" {
			http.Redirect(w, r, "/private-sso", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	parsed, _ := url.Parse(srv.URL)
	got, err := resolveURLWithTransport(srv.URL+"/short", []string{parsed.Hostname()}, srv.Client().Transport, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := srv.URL + "/private-sso"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if getCalls.Load() != 0 {
		t.Fatalf("regression: auth-walled redirect triggered %d redundant GET requests", getCalls.Load())
	}
}

func TestResolveURL_TimeoutDoesNotDoubleWaitWithGET(t *testing.T) {
	var totalCalls atomic.Int32
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalCalls.Add(1)
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(block)
		srv.Close()
	}()

	parsed, _ := url.Parse(srv.URL)
	timeout := 120 * time.Millisecond
	start := time.Now()
	got, err := resolveURLWithTransport(srv.URL+"/slow", []string{parsed.Hostname()}, srv.Client().Transport, timeout)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatalf("expected timeout error")
	}
	if got != srv.URL+"/slow" {
		t.Errorf("got %q, want original URL", got)
	}
	if totalCalls.Load() != 1 {
		t.Fatalf("regression: timeout triggered %d requests instead of 1 (double-timeout bug)", totalCalls.Load())
	}
	if elapsed > 2*timeout {
		t.Errorf("elapsed %v exceeded single timeout budget (%v)", elapsed, 2*timeout)
	}
}

func TestResolveURL_ThreeRedirectCapDoesNotRetryWithGET(t *testing.T) {
	var getCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			getCalls.Add(1)
		}
		switch r.URL.Path {
		case "/1":
			http.Redirect(w, r, "/2", http.StatusFound)
		case "/2":
			http.Redirect(w, r, "/3", http.StatusFound)
		case "/3":
			http.Redirect(w, r, "/4", http.StatusFound)
		case "/4":
			http.Redirect(w, r, "/5", http.StatusFound)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	parsed, _ := url.Parse(srv.URL)
	got, err := resolveURLWithTransport(srv.URL+"/1", []string{parsed.Hostname()}, srv.Client().Transport, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := srv.URL + "/4"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if getCalls.Load() != 0 {
		t.Fatalf("regression: 3-redirect cap triggered %d redundant GET requests", getCalls.Load())
	}
}

func BenchmarkResolveURL_NonShortener(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, _ = ResolveURL("https://github.com/johnste/finicky/issues/123")
	}
}

func BenchmarkResolveURL_FalsePositiveHost(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, _ = ResolveURL("https://chat.co/channels/engineering")
	}
}

func BenchmarkResolveURL_SafelinksUnwrap(b *testing.B) {
	safelink := "https://eur01.safelinks.protection.outlook.com/?url=https%3A%2F%2Fgithub.com%2Fjohnste%2Ffinicky&data=abc"
	for i := 0; i < b.N; i++ {
		_, _ = ResolveURL(safelink)
	}
}
