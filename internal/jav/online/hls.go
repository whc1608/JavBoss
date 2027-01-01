package online

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"javboss/internal/util"
)

// HLS 中转代理：服务端用与页面抓取相同的出口（系统/手动代理）拉取播放列表与
// 分片，供手机端访问。分片按后续顺序并行预取并缓存在内存里，手机直连 CDN 慢
// 或丢包时仍能保持缓冲；播放列表内的地址改写为相对本服务的地址，两个播放引擎
// （ExoPlayer 直连、libVLC 经本地鉴权代理）都能直接使用。
const (
	hlsProxyResourceLimit   = 16 << 20
	hlsProxyFetchTimeout    = 20 * time.Second
	hlsProxyPrefetchCount   = 3
	hlsProxyPrefetchWorkers = 5
	hlsProxyCacheMaxEntries = 128
	hlsProxyCacheMaxBytes   = 64 << 20
	hlsProxyCacheTTL        = 30 * time.Minute
	hlsProxySessionTTL      = 30 * time.Minute
	hlsProxyMaxSessions     = 6
	// hlsProxyPlaylistCacheTTL keeps rewritten VOD playlists short-lived so retries
	// and both playback engines are served without re-fetching the slow CDN.
	hlsProxyPlaylistCacheTTL = 5 * time.Minute
	hlsProxyPlaylistCacheMax = 8
)

var (
	// ErrHLSSessionNotFound reports an unknown or expired playlist session.
	ErrHLSSessionNotFound = errors.New("hls playlist session not found")
	// ErrHLSResourceNotFound reports an out-of-range resource index.
	ErrHLSResourceNotFound = errors.New("hls resource not found")

	hlsProxyClient  = util.NewHTTPClient(hlsProxyFetchTimeout)
	hlsResourcePool = newHLSResourceCache()
	hlsSessions     = newHLSSessionStore()

	// hlsRelayToken is a random per-process capability embedded in relay URLs.
	// It lets players that cannot send session cookies (libVLC) fetch the relay
	// directly; without a valid token the relay endpoints refuse the request.
	hlsRelayToken = newHLSSessionID() + newHLSSessionID()

	hlsPlaylistMu       sync.Mutex
	hlsPlaylistCache    = make(map[string]hlsPlaylistCacheEntry)
	hlsPlaylistInflight = make(map[string]*hlsPlaylistFetch)
)

// HLSRelayToken returns the capability token required by the HLS relay endpoints.
func HLSRelayToken() string {
	return hlsRelayToken
}

// ValidHLSRelayToken reports whether token matches the process capability.
func ValidHLSRelayToken(token string) bool {
	return token != "" && token == hlsRelayToken
}

type hlsPlaylistCacheEntry struct {
	playlist string
	session  *hlsSession
	expires  time.Time
}

type hlsPlaylistFetch struct {
	done     chan struct{}
	playlist string
	session  *hlsSession
	err      error
}

type hlsCacheEntry struct {
	done        chan struct{}
	data        []byte
	contentType string
	status      int
	err         error
	storedAt    time.Time
}

type hlsResourceCache struct {
	mu         sync.Mutex
	entries    map[string]*hlsCacheEntry
	order      []string
	totalBytes int64
	sem        chan struct{}
}

func newHLSResourceCache() *hlsResourceCache {
	return &hlsResourceCache{
		entries: make(map[string]*hlsCacheEntry),
		sem:     make(chan struct{}, hlsProxyPrefetchWorkers),
	}
}

// fetch returns the cached entry for upstream or starts downloading it. Failed
// downloads are dropped from the map so a later retry can fetch them again.
func (c *hlsResourceCache) fetch(upstream, referer string) *hlsCacheEntry {
	c.mu.Lock()
	if entry, ok := c.entries[upstream]; ok {
		inFlight := entry.storedAt.IsZero() && entry.err == nil
		fresh := !entry.storedAt.IsZero() && time.Since(entry.storedAt) < hlsProxyCacheTTL
		if inFlight || fresh {
			c.mu.Unlock()
			return entry
		}
		delete(c.entries, upstream)
	}
	entry := &hlsCacheEntry{done: make(chan struct{})}
	c.entries[upstream] = entry
	c.mu.Unlock()

	go func() {
		defer close(entry.done)
		ctx, cancel := context.WithTimeout(context.Background(), hlsProxyFetchTimeout+5*time.Second)
		defer cancel()
		select {
		case c.sem <- struct{}{}:
		case <-ctx.Done():
			c.finish(upstream, entry, nil, "", 0, ctx.Err())
			return
		}
		defer func() { <-c.sem }()
		data, contentType, status, err := fetchHLSUpstream(ctx, upstream, referer)
		if err == nil && status != http.StatusOK {
			err = fmt.Errorf("hls upstream returned HTTP %d", status)
		}
		c.finish(upstream, entry, data, contentType, status, err)
	}()
	return entry
}

func (c *hlsResourceCache) finish(upstream string, entry *hlsCacheEntry, data []byte, contentType string, status int, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry.data = data
	entry.contentType = contentType
	entry.status = status
	entry.err = err
	if err != nil {
		if cur, ok := c.entries[upstream]; ok && cur == entry {
			delete(c.entries, upstream)
		}
		return
	}
	entry.storedAt = time.Now()
	c.totalBytes += int64(len(data))
	c.order = append(c.order, upstream)
	c.evictLocked()
}

func (c *hlsResourceCache) evictLocked() {
	for len(c.order) > hlsProxyCacheMaxEntries || c.totalBytes > hlsProxyCacheMaxBytes {
		oldest := c.order[0]
		c.order = c.order[1:]
		entry, ok := c.entries[oldest]
		if !ok {
			continue
		}
		delete(c.entries, oldest)
		c.totalBytes -= int64(len(entry.data))
	}
}

type hlsSession struct {
	id         string
	referer    string
	resources  []string
	segments   []int
	segmentPos map[int]int
	expires    time.Time
}

type hlsSessionStore struct {
	mu    sync.Mutex
	items map[string]*hlsSession
	order []string
}

func newHLSSessionStore() *hlsSessionStore {
	return &hlsSessionStore{items: make(map[string]*hlsSession)}
}

func (s *hlsSessionStore) put(session *hlsSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[session.id]; !ok {
		s.order = append(s.order, session.id)
	}
	s.items[session.id] = session
	now := time.Now()
	for len(s.order) > hlsProxyMaxSessions || (len(s.order) > 0 && now.After(s.items[s.order[0]].expires)) {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.items, oldest)
	}
}

func (s *hlsSessionStore) get(id string) *hlsSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.items[id]
	if !ok {
		return nil
	}
	if time.Now().After(session.expires) {
		delete(s.items, id)
		return nil
	}
	return session
}

func (s *hlsSessionStore) reopen(session *hlsSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[session.id]; !ok {
		s.items[session.id] = session
		s.order = append(s.order, session.id)
	}
	for len(s.order) > hlsProxyMaxSessions {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.items, oldest)
	}
}

// WarmHLSPlaylist starts rewriting an upstream HLS playlist in the background
// right after stream resolution, so the first playback request hits the cache
// instead of waiting on the slow provider CDN.
func WarmHLSPlaylist(upstreamURL, referer string) {
	if !strings.HasPrefix(upstreamURL, "http://") && !strings.HasPrefix(upstreamURL, "https://") {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hlsProxyFetchTimeout+5*time.Second)
		defer cancel()
		_, _ = RewriteHLSPlaylist(ctx, upstreamURL, referer)
	}()
}

// RewriteHLSPlaylist fetches an upstream HLS playlist and rewrites its URIs to
// paths served by this server. Results are cached briefly and shared between
// concurrent requests.
func RewriteHLSPlaylist(ctx context.Context, upstreamURL, referer string) (string, error) {
	key := upstreamURL + "\x00" + referer
	hlsPlaylistMu.Lock()
	if entry, ok := hlsPlaylistCache[key]; ok && time.Now().Before(entry.expires) {
		hlsPlaylistMu.Unlock()
		if entry.session != nil {
			hlsSessions.reopen(entry.session)
		}
		return entry.playlist, nil
	}
	if inflight, ok := hlsPlaylistInflight[key]; ok {
		hlsPlaylistMu.Unlock()
		select {
		case <-inflight.done:
			return inflight.playlist, inflight.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	fetch := &hlsPlaylistFetch{done: make(chan struct{})}
	hlsPlaylistInflight[key] = fetch
	hlsPlaylistMu.Unlock()

	// 用独立的超时上下文拉取：调用方（播放器/本地代理）断开也不浪费已完成的抓取
	fetchCtx, cancel := context.WithTimeout(context.Background(), hlsProxyFetchTimeout+5*time.Second)
	playlist, session, err := rewriteHLSPlaylistUncached(fetchCtx, upstreamURL, referer)
	cancel()
	fetch.playlist, fetch.session, fetch.err = playlist, session, err

	hlsPlaylistMu.Lock()
	delete(hlsPlaylistInflight, key)
	if err == nil {
		if len(hlsPlaylistCache) >= hlsProxyPlaylistCacheMax {
			for staleKey := range hlsPlaylistCache {
				delete(hlsPlaylistCache, staleKey)
			}
		}
		hlsPlaylistCache[key] = hlsPlaylistCacheEntry{
			playlist: playlist,
			session:  session,
			expires:  time.Now().Add(hlsProxyPlaylistCacheTTL),
		}
	}
	hlsPlaylistMu.Unlock()
	close(fetch.done)
	return playlist, err
}

func rewriteHLSPlaylistUncached(ctx context.Context, upstreamURL, referer string) (string, *hlsSession, error) {
	data, _, status, err := fetchHLSUpstream(ctx, upstreamURL, referer)
	if err != nil {
		return "", nil, err
	}
	if status != http.StatusOK {
		return "", nil, fmt.Errorf("hls upstream playlist returned HTTP %d", status)
	}
	base, err := url.Parse(upstreamURL)
	if err != nil {
		return "", nil, err
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	if strings.Contains(text, "#EXT-X-STREAM-INF") {
		return rewriteHLSMasterPlaylist(text, base, referer), nil, nil
	}

	session := &hlsSession{
		id:         newHLSSessionID(),
		referer:    referer,
		segmentPos: make(map[int]int),
		expires:    time.Now().Add(hlsProxySessionTTL),
	}
	rewritten := rewriteHLSMediaPlaylist(text, base, session)

	hlsSessions.put(session)
	for pos := 0; pos < len(session.segments) && pos < hlsProxyPrefetchCount; pos++ {
		hlsResourcePool.fetch(session.resources[session.segments[pos]], session.referer)
	}
	return rewritten, session, nil
}

func rewriteHLSMediaPlaylist(text string, base *url.URL, session *hlsSession) string {
	resourceIndex := make(map[string]int)
	addResource := func(uri string) int {
		if idx, ok := resourceIndex[uri]; ok {
			return idx
		}
		idx := len(session.resources)
		session.resources = append(session.resources, uri)
		resourceIndex[uri] = idx
		return idx
	}

	var out strings.Builder
	for _, line := range strings.Split(text, "\n") {
		cr := ""
		if strings.HasSuffix(line, "\r") {
			cr = "\r"
		}
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			out.WriteString(cr + "\n")
		case strings.HasPrefix(trimmed, "#"):
			rewritten := trimmed
			if strings.Contains(trimmed, `URI="`) && (strings.HasPrefix(trimmed, "#EXT-X-KEY") ||
				strings.HasPrefix(trimmed, "#EXT-X-MAP") || strings.HasPrefix(trimmed, "#EXT-X-SESSION-KEY")) {
				rewritten = rewriteTagURI(trimmed, func(raw string) string {
					resolved := resolveURIReference(base, raw)
					if resolved == "" {
						return raw
					}
					return fmt.Sprintf("res?pid=%s&i=%d&t=%s", session.id, addResource(resolved), hlsRelayToken)
				})
			}
			out.WriteString(rewritten + cr + "\n")
		default:
			resolved := resolveURIReference(base, trimmed)
			if resolved == "" {
				out.WriteString(line + "\n")
				continue
			}
			idx := addResource(resolved)
			session.segmentPos[idx] = len(session.segments)
			session.segments = append(session.segments, idx)
			out.WriteString(fmt.Sprintf("res?pid=%s&i=%d&t=%s%s\n", session.id, idx, hlsRelayToken, cr))
		}
	}
	return out.String()
}

// FetchHLSResource returns the bytes of a playlist resource (segment, key or
// init map), prefetching upcoming segments in parallel.
func FetchHLSResource(ctx context.Context, pid string, index int) ([]byte, string, error) {
	session := hlsSessions.get(pid)
	if session == nil {
		return nil, "", ErrHLSSessionNotFound
	}
	if index < 0 || index >= len(session.resources) {
		return nil, "", ErrHLSResourceNotFound
	}
	entry := hlsResourcePool.fetch(session.resources[index], session.referer)
	select {
	case <-entry.done:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	if entry.err != nil {
		return nil, entry.contentType, entry.err
	}
	if pos, ok := session.segmentPos[index]; ok {
		for offset := 1; offset <= hlsProxyPrefetchCount; offset++ {
			next := pos + offset
			if next >= len(session.segments) {
				break
			}
			hlsResourcePool.fetch(session.resources[session.segments[next]], session.referer)
		}
	}
	return entry.data, entry.contentType, nil
}

func rewriteHLSMasterPlaylist(text string, base *url.URL, referer string) string {
	var out strings.Builder
	for _, line := range strings.Split(text, "\n") {
		cr := ""
		if strings.HasSuffix(line, "\r") {
			cr = "\r"
		}
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			out.WriteString(cr + "\n")
		case strings.HasPrefix(trimmed, "#"):
			rewritten := trimmed
			if strings.Contains(trimmed, `URI="`) && (strings.HasPrefix(trimmed, "#EXT-X-MEDIA:") ||
				strings.HasPrefix(trimmed, "#EXT-X-I-FRAME-STREAM-INF")) {
				rewritten = rewriteTagURI(trimmed, func(raw string) string {
					resolved := resolveURIReference(base, raw)
					if resolved == "" {
						return raw
					}
					return "index.m3u8?" + hlsIndexQuery(resolved, referer)
				})
			}
			out.WriteString(rewritten + cr + "\n")
		default:
			resolved := resolveURIReference(base, trimmed)
			if resolved == "" {
				out.WriteString(line + "\n")
				continue
			}
			out.WriteString("index.m3u8?" + hlsIndexQuery(resolved, referer) + cr + "\n")
		}
	}
	return out.String()
}

func hlsIndexQuery(upstreamURL, referer string) string {
	values := url.Values{}
	values.Set("u", upstreamURL)
	if referer != "" {
		values.Set("ref", referer)
	}
	values.Set("t", hlsRelayToken)
	return values.Encode()
}

// rewriteTagURI rewrites the value of URI="..." inside an HLS tag line.
func rewriteTagURI(tag string, rewrite func(string) string) string {
	const marker = `URI="`
	start := strings.Index(tag, marker)
	if start < 0 {
		return tag
	}
	valueStart := start + len(marker)
	end := strings.Index(tag[valueStart:], `"`)
	if end < 0 {
		return tag
	}
	raw := tag[valueStart : valueStart+end]
	return tag[:valueStart] + rewrite(raw) + tag[valueStart+end:]
}

func resolveURIReference(base *url.URL, raw string) string {
	ref, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(ref)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return ""
	}
	return resolved.String()
}

func fetchHLSUpstream(ctx context.Context, target, referer string) ([]byte, string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("User-Agent", requestUA)
	req.Header.Set("Accept", "*/*")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := hlsProxyClient.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, hlsProxyResourceLimit+1))
	if err != nil {
		return nil, resp.Header.Get("Content-Type"), resp.StatusCode, err
	}
	if len(data) > hlsProxyResourceLimit {
		return nil, resp.Header.Get("Content-Type"), resp.StatusCode, errors.New("hls upstream response too large")
	}
	return data, resp.Header.Get("Content-Type"), resp.StatusCode, nil
}

func newHLSSessionID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}
