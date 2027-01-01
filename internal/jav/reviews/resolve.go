package reviews

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"javboss/internal/common/logging"
	"javboss/internal/jav/scrape"
	"javboss/internal/jav/scrape/javdb"
	"javboss/internal/util"
)

const (
	javDBAttemptTimeout   = 8 * time.Second
	javDBResolveBudget    = 24 * time.Second
	javDBSearchUserAgent  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	loopbackFallbackProxy = "http://127.0.0.1:7897"
)

var javDBMovieIDPattern = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// MovieIDResolver resolves a JAV code to a JavDB movie ID such as 7ynkVJ.
type MovieIDResolver interface {
	ResolveMovieID(ctx context.Context, code string) (string, error)
}

// JavDBResolver resolves codes through the metadata client and falls back to
// direct JavDB search requests when that client cannot reach the site.
type JavDBResolver struct {
	// LookupURL resolves a code through the application's metadata client.
	// Nil selects scrape.LookupJavDBURLByCode.
	LookupURL func(ctx context.Context, code string) (string, error)
	// BaseURL returns the JavDB origin for fallback searches. Nil selects the
	// configured provider origin, or the official site when none is configured.
	BaseURL func() string
	// Clients returns the fallback clients tried in order after LookupURL
	// fails at the network level. Nil selects the default proxy, direct,
	// environment and loopback clients.
	Clients func(targetURL string) []*http.Client
	// AttemptTimeout bounds each lookup attempt. Zero selects 8 seconds.
	AttemptTimeout time.Duration

	mu    sync.Mutex
	cache map[string]string
	group singleflight.Group
}

// NewJavDBResolver creates a resolver backed by the default metadata client.
func NewJavDBResolver() *JavDBResolver {
	return &JavDBResolver{}
}

var (
	defaultResolverOnce sync.Once
	defaultResolver     *JavDBResolver
)

// DefaultResolver returns the shared production resolver.
func DefaultResolver() *JavDBResolver {
	defaultResolverOnce.Do(func() {
		defaultResolver = NewJavDBResolver()
	})
	return defaultResolver
}

// ResolveMovieID returns the JavDB movie ID for a JAV code. Successful
// resolutions are cached in memory and duplicate concurrent lookups coalesce.
func (r *JavDBResolver) ResolveMovieID(ctx context.Context, code string) (string, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return "", fmt.Errorf("%w: empty code", ErrMovieNotFound)
	}
	key := strings.ToUpper(code)
	r.mu.Lock()
	cached := r.cache[key]
	r.mu.Unlock()
	if cached != "" {
		return cached, nil
	}

	value, err, _ := r.group.Do(key, func() (any, error) {
		r.mu.Lock()
		cached := r.cache[key]
		r.mu.Unlock()
		if cached != "" {
			return cached, nil
		}
		movieID, err := r.resolve(ctx, code)
		if err != nil {
			return "", err
		}
		r.mu.Lock()
		if r.cache == nil {
			r.cache = map[string]string{}
		}
		r.cache[key] = movieID
		r.mu.Unlock()
		return movieID, nil
	})
	if err != nil {
		return "", err
	}
	movieID, _ := value.(string)
	if movieID == "" {
		return "", fmt.Errorf("%w: code=%s", ErrMovieNotFound, code)
	}
	return movieID, nil
}

func (r *JavDBResolver) resolve(ctx context.Context, code string) (string, error) {
	timeout := r.AttemptTimeout
	if timeout <= 0 {
		timeout = javDBAttemptTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, javDBResolveBudget)
	defer cancel()

	// Prefer the metadata client so configured proxies and base URLs keep working.
	lookup := r.LookupURL
	if lookup == nil {
		lookup = scrape.LookupJavDBURLByCode
	}
	attemptCtx, attemptCancel := context.WithTimeout(ctx, timeout)
	detailURL, lookupErr := lookup(attemptCtx, code)
	attemptCancel()
	if lookupErr == nil {
		if movieID := JavDBMovieIDFromURL(detailURL); movieID != "" {
			return movieID, nil
		}
		// The metadata client returns the search URL when no single precise match exists.
		return "", fmt.Errorf("%w: code=%s", ErrMovieNotFound, code)
	}
	if errors.Is(lookupErr, scrape.ErrNotFound) || errors.Is(lookupErr, ErrMovieNotFound) {
		return "", fmt.Errorf("%w: code=%s", ErrMovieNotFound, code)
	}
	logging.Info("javdb reviews: metadata lookup code=%s failed, trying fallback search: %v", code, lookupErr)

	target := javDBSearchURL(r.baseURL(), code)
	lastErr := lookupErr
	for index, client := range r.clients(target) {
		if err := ctx.Err(); err != nil {
			lastErr = err
			break
		}
		attemptCtx, attemptCancel := context.WithTimeout(ctx, timeout)
		urls, searchErr := searchJavDBMovieURLs(attemptCtx, client, target, code)
		attemptCancel()
		if searchErr != nil {
			logging.Info("javdb reviews: fallback search attempt %d code=%s failed: %v", index+1, code, searchErr)
			lastErr = searchErr
			continue
		}
		movieID := singleMovieIDFromURLs(urls)
		if movieID == "" {
			return "", fmt.Errorf("%w: code=%s", ErrMovieNotFound, code)
		}
		return movieID, nil
	}
	return "", fmt.Errorf("javdb reviews resolve code=%s: %w", code, lastErr)
}

func (r *JavDBResolver) baseURL() string {
	if r.BaseURL != nil {
		if value := strings.TrimRight(strings.TrimSpace(r.BaseURL()), "/"); value != "" {
			return value
		}
	}
	if configured := strings.TrimRight(strings.TrimSpace(scrape.ProviderBaseURL(scrape.ProviderJavDB)), "/"); configured != "" {
		return configured
	}
	return javdb.DefaultBaseURL
}

func (r *JavDBResolver) clients(targetURL string) []*http.Client {
	if r.Clients != nil {
		return r.Clients(targetURL)
	}
	return defaultFallbackClients(targetURL)
}

// JavDBMovieIDFromURL extracts the movie ID from a JavDB detail URL such as
// https://javdb.com/v/7ynkVJ.
func JavDBMovieIDFromURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) < 2 || segments[0] != "v" || !javDBMovieIDPattern.MatchString(segments[1]) {
		return ""
	}
	return segments[1]
}

func singleMovieIDFromURLs(urls []string) string {
	var ids []string
	for _, target := range urls {
		movieID := JavDBMovieIDFromURL(target)
		if movieID == "" || slices.Contains(ids, movieID) {
			continue
		}
		ids = append(ids, movieID)
	}
	if len(ids) != 1 {
		return ""
	}
	return ids[0]
}

func javDBSearchURL(baseURL, code string) string {
	return strings.TrimRight(baseURL, "/") + "/search?q=" + url.QueryEscape(strings.TrimSpace(code)) + "&f=all"
}

func searchJavDBMovieURLs(ctx context.Context, client *http.Client, target, code string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", javDBSearchUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Cookie", "over18=1")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxResponseBytes {
		return nil, errors.New("javdb search response too large")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("javdb search http %d", resp.StatusCode)
	}
	return javdb.SearchMovieURLsFromHTML(body, code, target)
}

// defaultFallbackClients lists the transports tried when the metadata client
// cannot reach JavDB: direct, environment proxies, then a local loopback proxy.
// The proxy already used by the metadata client is skipped to save time.
func defaultFallbackClients(targetURL string) []*http.Client {
	firstProxy := ""
	if req, err := http.NewRequest(http.MethodGet, targetURL, nil); err == nil {
		if proxyURL, proxyErr := util.DetectProxyFunc()(req); proxyErr == nil && proxyURL != nil {
			firstProxy = proxyKey(proxyURL)
		}
	}
	candidates := []string{""}
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			candidates = append(candidates, value)
		}
	}
	candidates = append(candidates, loopbackFallbackProxy)

	seen := map[string]bool{}
	if firstProxy != "" {
		seen[firstProxy] = true
	} else {
		// An empty key means the metadata client already tried a direct connection.
		seen[""] = true
	}
	var clients []*http.Client
	for _, candidate := range candidates {
		proxyURL, ok := normalizeProxyURL(candidate)
		if !ok {
			continue
		}
		key := proxyKey(proxyURL)
		if seen[key] {
			continue
		}
		seen[key] = true
		clients = append(clients, newFallbackHTTPClient(proxyURL))
	}
	return clients
}

func normalizeProxyURL(raw string) (*url.URL, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, true
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return nil, false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return parsed, true
	default:
		return nil, false
	}
}

func proxyKey(proxyURL *url.URL) string {
	if proxyURL == nil {
		return ""
	}
	return strings.ToLower(proxyURL.String())
}

func newFallbackHTTPClient(proxyURL *url.URL) *http.Client {
	var proxy func(*http.Request) (*url.URL, error)
	if proxyURL != nil {
		proxy = http.ProxyURL(proxyURL)
	}
	transport := &http.Transport{
		Proxy:             proxy,
		ForceAttemptHTTP2: true,
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS13},
		MaxIdleConns:      8,
		IdleConnTimeout:   30 * time.Second,
	}
	return &http.Client{Transport: transport, Timeout: javDBAttemptTimeout + 2*time.Second}
}
