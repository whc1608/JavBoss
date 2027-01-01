package reviews

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const javDBSearchResultsHTML = `<!doctype html><html><body>
<div class="movie-list h cols-4 vcols-8">
  <div class="item"><a href="/v/7ynkVJ"><div class="video-title"><strong>START-660</strong> サンプル作品</div></a></div>
  <div class="item"><a href="/v/VwQk8q"><div class="video-title"><strong>STARS-660</strong> Other title</div></a></div>
  <div class="item"><a href="/v/QV7Pn"><div class="video-title"><strong>START-661</strong> Another title</div></a></div>
</div>
</body></html>`

func TestJavDBMovieIDFromURL(t *testing.T) {
	for _, tc := range []struct {
		rawURL string
		want   string
	}{
		{rawURL: "https://javdb.com/v/7ynkVJ", want: "7ynkVJ"},
		{rawURL: "https://javdb.com/v/7ynkVJ/", want: "7ynkVJ"},
		{rawURL: "https://javdb.com/v/7ynkVJ?locale=zh", want: "7ynkVJ"},
		{rawURL: "https://mirror.example/v/aB12cd/reviews", want: "aB12cd"},
		{rawURL: "/v/abc123", want: "abc123"},
		{rawURL: "https://javdb.com/search?q=START-660&f=all", want: ""},
		{rawURL: "https://javdb.com/actors/abc123", want: ""},
		{rawURL: "https://javdb.com/v/", want: ""},
		{rawURL: "https://javdb.com/v/a-b", want: ""},
		{rawURL: "", want: ""},
	} {
		if got := JavDBMovieIDFromURL(tc.rawURL); got != tc.want {
			t.Fatalf("JavDBMovieIDFromURL(%q) = %q, want %q", tc.rawURL, got, tc.want)
		}
	}
}

func TestResolveMovieIDUsesLookupAndCaches(t *testing.T) {
	calls := 0
	resolver := &JavDBResolver{
		LookupURL: func(_ context.Context, code string) (string, error) {
			calls++
			if code != "START-660" {
				t.Fatalf("lookup code = %q", code)
			}
			return "https://javdb.com/v/7ynkVJ", nil
		},
		Clients: func(string) []*http.Client {
			t.Fatalf("fallback clients must not be used after a successful lookup")
			return nil
		},
	}
	for range 2 {
		movieID, err := resolver.ResolveMovieID(context.Background(), "START-660")
		if err != nil {
			t.Fatalf("ResolveMovieID: %v", err)
		}
		if movieID != "7ynkVJ" {
			t.Fatalf("movieID = %q, want 7ynkVJ", movieID)
		}
	}
	if calls != 1 {
		t.Fatalf("lookup calls = %d, want cached result", calls)
	}
}

func TestResolveMovieIDSearchURLMeansNotFound(t *testing.T) {
	resolver := &JavDBResolver{
		LookupURL: func(context.Context, string) (string, error) {
			return "https://javdb.com/search?q=START-660&f=all", nil
		},
		Clients: func(string) []*http.Client {
			t.Fatalf("fallback clients must not be used when the search found no precise match")
			return nil
		},
	}
	if _, err := resolver.ResolveMovieID(context.Background(), "START-660"); !errors.Is(err, ErrMovieNotFound) {
		t.Fatalf("ResolveMovieID error = %v, want ErrMovieNotFound", err)
	}
}

func TestResolveMovieIDFallsBackToSearch(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/search" || !strings.EqualFold(r.URL.Query().Get("q"), "START-660") || r.URL.Query().Get("f") != "all" {
			t.Errorf("fallback request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		if ua := r.Header.Get("User-Agent"); !strings.Contains(ua, "Chrome/") {
			t.Errorf("fallback User-Agent = %q", ua)
		}
		if cookie := r.Header.Get("Cookie"); cookie != "over18=1" {
			t.Errorf("fallback Cookie = %q", cookie)
		}
		_, _ = io.WriteString(w, javDBSearchResultsHTML)
	}))
	defer server.Close()

	resolver := &JavDBResolver{
		LookupURL: func(context.Context, string) (string, error) {
			return "", errors.New("dial javdb.com: connection timed out")
		},
		BaseURL:        func() string { return server.URL },
		Clients:        func(string) []*http.Client { return []*http.Client{server.Client()} },
		AttemptTimeout: 2 * time.Second,
	}
	movieID, err := resolver.ResolveMovieID(context.Background(), "start-660")
	if err != nil {
		t.Fatalf("ResolveMovieID: %v", err)
	}
	if movieID != "7ynkVJ" {
		t.Fatalf("movieID = %q, want 7ynkVJ", movieID)
	}
	if requests.Load() != 1 {
		t.Fatalf("fallback requests = %d, want 1", requests.Load())
	}
}

func TestResolveMovieIDFallbackWithoutMatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<div class="movie-list h cols-4 vcols-8"><div class="item"><a href="/v/VwQk8q"><div class="video-title"><strong>STARS-660</strong> Other</div></a></div></div>`)
	}))
	defer server.Close()
	resolver := &JavDBResolver{
		LookupURL:      func(context.Context, string) (string, error) { return "", errors.New("network down") },
		BaseURL:        func() string { return server.URL },
		Clients:        func(string) []*http.Client { return []*http.Client{server.Client()} },
		AttemptTimeout: 2 * time.Second,
	}
	if _, err := resolver.ResolveMovieID(context.Background(), "START-660"); !errors.Is(err, ErrMovieNotFound) {
		t.Fatalf("ResolveMovieID error = %v, want ErrMovieNotFound", err)
	}
}

func TestResolveMovieIDFallbackAmbiguous(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<div class="movie-list h cols-4 vcols-8">
			<div class="item"><a href="/v/first1"><div class="video-title"><strong>START-660</strong> One</div></a></div>
			<div class="item"><a href="/v/second"><div class="video-title"><strong>START-660</strong> Two</div></a></div>
		</div>`)
	}))
	defer server.Close()
	resolver := &JavDBResolver{
		LookupURL:      func(context.Context, string) (string, error) { return "", errors.New("network down") },
		BaseURL:        func() string { return server.URL },
		Clients:        func(string) []*http.Client { return []*http.Client{server.Client()} },
		AttemptTimeout: 2 * time.Second,
	}
	if _, err := resolver.ResolveMovieID(context.Background(), "START-660"); !errors.Is(err, ErrMovieNotFound) {
		t.Fatalf("ResolveMovieID error = %v, want ErrMovieNotFound", err)
	}
}

func TestResolveMovieIDFallbackReturnsLastError(t *testing.T) {
	var failures atomic.Int32
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		failures.Add(1)
		http.Error(w, "blocked", http.StatusBadGateway)
	}))
	defer failing.Close()
	resolver := &JavDBResolver{
		LookupURL: func(context.Context, string) (string, error) { return "", errors.New("lookup failed") },
		BaseURL:   func() string { return failing.URL },
		Clients: func(string) []*http.Client {
			return []*http.Client{failing.Client(), failing.Client()}
		},
		AttemptTimeout: 2 * time.Second,
	}
	_, err := resolver.ResolveMovieID(context.Background(), "START-660")
	if err == nil {
		t.Fatalf("ResolveMovieID succeeded, want error")
	}
	if errors.Is(err, ErrMovieNotFound) {
		t.Fatalf("ResolveMovieID error = %v, want upstream failure rather than not found", err)
	}
	if !strings.Contains(err.Error(), "http 502") {
		t.Fatalf("ResolveMovieID error = %v, want search http status", err)
	}
	if failures.Load() != 2 {
		t.Fatalf("fallback attempts = %d, want both clients tried", failures.Load())
	}
}

func TestNormalizeProxyURL(t *testing.T) {
	for _, tc := range []struct {
		raw       string
		want      string
		wantValid bool
	}{
		{raw: "", want: "", wantValid: true},
		{raw: "127.0.0.1:7897", want: "http://127.0.0.1:7897", wantValid: true},
		{raw: " http://127.0.0.1:7897 ", want: "http://127.0.0.1:7897", wantValid: true},
		{raw: "socks5://127.0.0.1:1080", want: "socks5://127.0.0.1:1080", wantValid: true},
		{raw: "ftp://127.0.0.1:21", wantValid: false},
		{raw: "://broken", wantValid: false},
	} {
		parsed, ok := normalizeProxyURL(tc.raw)
		if ok != tc.wantValid {
			t.Fatalf("normalizeProxyURL(%q) ok = %t, want %t", tc.raw, ok, tc.wantValid)
		}
		if !ok {
			continue
		}
		got := ""
		if parsed != nil {
			got = parsed.String()
		}
		if got != tc.want {
			t.Fatalf("normalizeProxyURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
