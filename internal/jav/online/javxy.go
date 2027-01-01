package online

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"javboss/internal/util"
)

const (
	javxyMainBase   = "https://javxy.cc.cd"
	javxyWorkerBase = "https://worker.javxy.cc.cd"
	javxyClientID   = "laosiji-new"
	javxyCacheTTL   = 20 * time.Minute
	javxyTimeout    = 6 * time.Second
	javxyMaxBytes   = 1 << 20
	javxyStatusTTL  = 5 * time.Minute
	// javxyBlockTTL skips probing the trailer provider for a while after it
	// failed completely, so its timeouts never delay the full-stream lookup.
	javxyBlockTTL = 5 * time.Minute
)

// javxyEndpoints returns the trailer API bases in preference order. The main
// site is tried first; the worker is the fallback when the main site is
// blocked or rate-limited.
func javxyEndpoints() []string {
	return []string{javxyMainBase, javxyWorkerBase}
}

var (
	// The worker lists the same sample qualities the JavBoss userscript
	// exposes; order them from best to worst.
	javxyQualityOrder = []string{
		"4k", "hhb", "1080p", "hmb", "720p", "mhb", "540p", "mmb", "480p", "396p", "360p", "240p",
	}

	javxyClient = util.NewHTTPClient(javxyTimeout)

	javxyCacheMu sync.Mutex
	javxyCache   = make(map[string]cachedSource)

	javxyStatusMu    sync.Mutex
	javxyStatusCache = make(map[string]javxyStatusEntry)

	javxyBlockMu      sync.Mutex
	javxyBlockedUntil time.Time
)

type javxyStatusEntry struct {
	available bool
	expires   time.Time
}

type javxyResponse struct {
	Quality   string            `json:"quality"`
	Qualities map[string]string `json:"qualities"`
	Trailer   string            `json:"trailer"`
	Source    string            `json:"source"`
	Type      string            `json:"type"`
	Urls      []string          `json:"urls"`
}

// resolveJavxyCached applies the provider cache and temporarily skips the
// trailer provider after a failed lookup so its timeouts do not add latency.
func resolveJavxyCached(ctx context.Context, code string, fresh bool) (Source, error) {
	key := strings.ToUpper(strings.TrimSpace(code))
	if key == "" {
		return Source{}, ErrNotFound
	}
	if fresh {
		javxyBlockMu.Lock()
		javxyBlockedUntil = time.Time{}
		javxyBlockMu.Unlock()
	} else {
		if source, ok := loadJavxyCached(key); ok {
			return source, nil
		}
		javxyBlockMu.Lock()
		blocked := time.Now().Before(javxyBlockedUntil)
		javxyBlockMu.Unlock()
		if blocked {
			return Source{}, ErrNotFound
		}
	}
	source, err := resolveJavxy(ctx, code)
	if err != nil {
		javxyBlockMu.Lock()
		javxyBlockedUntil = time.Now().Add(javxyBlockTTL)
		javxyBlockMu.Unlock()
		return Source{}, err
	}
	storeJavxyCached(key, source)
	return source, nil
}

// resolveJavxy asks the public JavBoss userscript worker for a playable sample
// stream. The worker is reachable without browser verification, unlike the
// provider pages themselves.
func resolveJavxy(ctx context.Context, code string) (Source, error) {
	key := strings.ToUpper(strings.TrimSpace(code))
	if key == "" {
		return Source{}, ErrNotFound
	}
	if source, ok := loadJavxyCached(key); ok {
		return source, nil
	}

	ctx, cancel := context.WithTimeout(ctx, javxyTimeout)
	defer cancel()

	var payload javxyResponse
	var usedBase string
	for _, base := range javxyEndpoints() {
		if !javxyProxyAvailable(base) {
			continue
		}
		target := fmt.Sprintf(
			"%s/api/trailers/%s?client=%s",
			base,
			url.PathEscape(key),
			javxyClientID,
		)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Accept", "application/json,text/plain,*/*")
		req.Header.Set("User-Agent", requestUA)

		resp, err := javxyClient.Do(req)
		if err != nil {
			continue
		}
		status := resp.StatusCode
		if status == http.StatusOK {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, javxyMaxBytes))
			resp.Body.Close()
			if readErr == nil && json.Unmarshal(body, &payload) == nil {
				usedBase = base
				break
			}
			continue
		}
		resp.Body.Close()
		if status == http.StatusTooManyRequests || status == http.StatusForbidden || status == http.StatusUnauthorized {
			// The main site is blocking us; fall through to the next endpoint.
			continue
		}
	}
	if usedBase == "" {
		return Source{}, ErrNotFound
	}
	stream := pickJavxyStream(payload)
	if stream == "" {
		return Source{}, ErrNotFound
	}

	provider := "Javxy"
	if name := strings.TrimSpace(payload.Source); name != "" {
		provider = "Javxy · " + name
	}
	source := Source{
		Provider:   provider,
		PageURL:    usedBase + "/",
		StreamURL:  stream,
		StreamType: streamTypeOf(stream),
		Kind:       "trailer",
		Qualities:  validJavxyQualities(payload),
	}
	storeJavxyCached(key, source)
	return source, nil
}

// javxyProxyAvailable probes the lightweight proxy status endpoint and caches
// a negative result briefly. Network errors or unknown responses do not block
// the actual lookup - only an explicit {"enabled":false} does.
func javxyProxyAvailable(base string) bool {
	javxyStatusMu.Lock()
	entry, ok := javxyStatusCache[base]
	javxyStatusMu.Unlock()
	if ok && time.Now().Before(entry.expires) {
		return entry.available
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	target := fmt.Sprintf("%s/api/trailers/proxy/status?client=%s", base, javxyClientID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return true
	}
	resp, err := javxyClient.Do(req)
	if err != nil {
		return true
	}
	defer resp.Body.Close()
	available := true
	if resp.StatusCode == http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var status struct {
			Enabled *bool `json:"enabled"`
		}
		if json.Unmarshal(body, &status) == nil && status.Enabled != nil && !*status.Enabled {
			available = false
		}
	}
	javxyStatusMu.Lock()
	javxyStatusCache[base] = javxyStatusEntry{available: available, expires: time.Now().Add(javxyStatusTTL)}
	javxyStatusMu.Unlock()
	return available
}

func validJavxyQualities(payload javxyResponse) map[string]string {
	out := make(map[string]string)
	for quality, stream := range payload.Qualities {
		if validStreamURL(stream) != "" {
			out[quality] = stream
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func pickJavxyStream(payload javxyResponse) string {
	for _, quality := range javxyQualityOrder {
		if stream := validStreamURL(payload.Qualities[quality]); stream != "" {
			return stream
		}
	}
	if stream := validStreamURL(payload.Trailer); stream != "" {
		return stream
	}
	for _, stream := range payload.Urls {
		if valid := validStreamURL(stream); valid != "" {
			return valid
		}
	}
	for _, stream := range payload.Qualities {
		if valid := validStreamURL(stream); valid != "" {
			return valid
		}
	}
	return ""
}

func validStreamURL(value string) string {
	stream := strings.TrimSpace(value)
	if !strings.HasPrefix(stream, "http://") && !strings.HasPrefix(stream, "https://") {
		return ""
	}
	return stream
}

func streamTypeOf(stream string) string {
	if strings.Contains(strings.ToLower(stream), ".m3u8") {
		return "hls"
	}
	return "direct"
}

func loadJavxyCached(key string) (Source, bool) {
	javxyCacheMu.Lock()
	defer javxyCacheMu.Unlock()
	entry, ok := javxyCache[key]
	if !ok {
		return Source{}, false
	}
	if time.Now().After(entry.expires) {
		delete(javxyCache, key)
		return Source{}, false
	}
	return entry.source, true
}

func storeJavxyCached(key string, source Source) {
	javxyCacheMu.Lock()
	defer javxyCacheMu.Unlock()
	javxyCache[key] = cachedSource{source: source, expires: time.Now().Add(javxyCacheTTL)}
}
