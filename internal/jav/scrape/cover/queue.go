package cover

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"javboss/internal/common/logging"
	"javboss/internal/jav/scrape"
	"javboss/internal/jav/scrape/javdb"
	"javboss/internal/util"
)

// queue coordinates background cover downloads.
type queue struct {
	tasks      chan string
	forceTasks chan string
	coverDir   string
	workers    int
	providers  []scrape.Provider
	mu         sync.Mutex
	scheduled  map[string]struct{}
}

const (
	minValidCoverSizeBytes int64 = 5 * 1024
	minValidCoverWidth           = 480
	// Most providers cap covers at ~840px, so a higher early-exit threshold
	// would probe every provider for every cover and invite rate limiting.
	minPreferredCoverWidth = 800
	minRefreshCoverWidth   = 800
	coverProviderTimeout   = 8 * time.Second
)

var errInvalidCover = errors.New("invalid cover")
var errCoverNotFound = errors.New("cover not found")

var lookupJavByCode = scrape.LookupJavByCode

// newQueue creates a queue with the built-in cover providers.
func newQueue(coverDir string) *queue {
	coverDir = strings.TrimSpace(coverDir)
	if coverDir == "" {
		return nil
	}
	return &queue{
		tasks:      make(chan string, 5000), // larger buffer to reduce producer blocking
		forceTasks: make(chan string, 1024),
		coverDir:   coverDir,
		workers:    8,
		providers: []scrape.Provider{
			scrape.ProviderJavBus,
			scrape.ProviderJavDatabase,
			scrape.ProviderThePornDB,
			scrape.ProviderJavDBAPI,
			scrape.ProviderAvsox,
		},
		scheduled: make(map[string]struct{}),
	}
}

// Start launches the worker; safe to call with nil queue.
func (m *queue) Start(ctx context.Context) {
	if m == nil {
		return
	}
	if m.workers <= 0 {
		m.workers = 1
	}
	for i := 0; i < m.workers; i++ {
		go m.worker(ctx)
	}
}

// Enqueue schedules a cover download; blocks when queue is full.
func (m *queue) Enqueue(code string) {
	if m == nil {
		return
	}
	code = normalizeCode(code)
	if code == "" {
		return
	}
	if m.tasks == nil {
		return
	}
	if !m.reserve(code) {
		return
	}
	m.tasks <- code
}

// enqueueForce schedules a cover refresh that ignores an existing file.
func (m *queue) enqueueForce(code string) {
	if m == nil {
		return
	}
	code = normalizeCode(code)
	if code == "" {
		return
	}
	if m.forceTasks == nil {
		return
	}
	if !m.reserveForce(code) {
		return
	}
	m.forceTasks <- code
}

func (m *queue) reserve(code string) bool {
	return m.reserveKey(code)
}

func (m *queue) reserveForce(code string) bool {
	return m.reserveKey("force:" + code)
}

func (m *queue) reserveKey(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.scheduled == nil {
		m.scheduled = make(map[string]struct{})
	}
	if _, ok := m.scheduled[key]; ok {
		return false
	}
	m.scheduled[key] = struct{}{}
	return true
}

func (m *queue) worker(ctx context.Context) {
	if m == nil {
		return
	}
	_ = os.MkdirAll(m.coverDir, 0o755)
	for {
		select {
		case <-ctx.Done():
			return
		case code := <-m.tasks:
			func() {
				defer m.clearScheduled(code)
				if err := handleTask(ctx, m.coverDir, m.providers, code); err != nil {
					logging.Error("jav cover: code=%s err=%v", code, err)
				}
			}()
		case code := <-m.forceTasks:
			func() {
				defer m.clearScheduledForce(code)
				if err := handleTaskWithOptions(ctx, m.coverDir, m.providers, code, true); err != nil {
					logging.Error("jav cover refresh: code=%s err=%v", code, err)
				}
			}()
		}
	}
}

func (m *queue) clearScheduled(code string) {
	code = normalizeCode(code)
	if code == "" {
		return
	}
	m.clearKey(code)
}

func (m *queue) clearScheduledForce(code string) {
	code = normalizeCode(code)
	if code == "" {
		return
	}
	m.clearKey("force:" + code)
}

func (m *queue) clearKey(key string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	delete(m.scheduled, key)
	m.mu.Unlock()
}

func handleTask(ctx context.Context, coverDir string, providers []scrape.Provider, code string) error {
	return handleTaskWithOptions(ctx, coverDir, providers, code, false)
}

func handleTaskWithOptions(ctx context.Context, coverDir string, providers []scrape.Provider, code string, force bool) error {
	code = normalizeCode(code)
	if code == "" {
		return errors.New("empty code")
	}
	if !force && exists(coverDir, code) {
		return nil
	}
	if !force {
		return downloadCoverFromProviders(ctx, coverDir, providers, code)
	}

	oldPath, oldExists := FindPath(coverDir, code)
	oldWidth, oldHasWidth := 0, false
	if oldExists {
		oldWidth, oldHasWidth = coverImageWidth(oldPath)
	}
	fetched, err := fetchCoverFromProviders(ctx, coverDir, providers, code)
	if err != nil {
		return err
	}
	if oldExists && oldHasWidth && fetched.hasWidth && fetched.width < oldWidth {
		fetched.discard()
		return nil
	}
	return fetched.commit()
}

// refreshLowQualityCovers re-downloads cached covers that are too small for the
// detail view. It runs once after startup and is rate limited.
func (m *queue) refreshLowQualityCovers(ctx context.Context) {
	if m == nil {
		return
	}
	entries, err := os.ReadDir(m.coverDir)
	if err != nil {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if !slices.Contains(knownExts, ext) {
			continue
		}
		width, ok := coverImageWidth(filepath.Join(m.coverDir, entry.Name()))
		if ok && width >= minRefreshCoverWidth {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		m.enqueueForce(strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())))
	}
}

func fetchCoverFromProviders(ctx context.Context, coverDir string, providers []scrape.Provider, code string) (*fetchedCover, error) {
	var lastErr error
	var best *fetchedCover
	for _, provider := range providers {
		if err := ctx.Err(); err != nil {
			best.discard()
			return nil, err
		}
		// Each provider gets its own budget for both metadata and image download.
		providerCtx, cancel := context.WithTimeout(ctx, coverProviderTimeout)
		info, err := lookupJavByCode(providerCtx, code, provider)
		if err != nil {
			cancel()
			if errors.Is(err, scrape.ErrNotFound) {
				continue
			}
			lastErr = err
			logging.Error("fetch cover metadata failed: provider=%s code=%s err=%v", provider.String(), code, err)
			continue
		}

		coverURL := ""
		if info != nil {
			coverURL = strings.TrimSpace(info.CoverURL)
		}
		if coverURL == "" {
			cancel()
			continue
		}
		fetched, err := fetchCover(providerCtx, coverDir, code, NormalizeCoverURL(coverURL), true)
		cancel()
		if err != nil {
			if errors.Is(err, errCoverNotFound) || errors.Is(err, errInvalidCover) {
				lastErr = err
				continue
			}
			lastErr = err
			logging.Error("download cover failed: provider=%s code=%s err=%v", provider.String(), code, err)
			continue
		}
		if !fetched.hasWidth || fetched.width >= minPreferredCoverWidth {
			best.discard()
			return fetched, nil
		}
		if best == nil || fetched.width > best.width {
			best.discard()
			best = fetched
		} else {
			fetched.discard()
		}
	}
	if err := ctx.Err(); err != nil {
		best.discard()
		return nil, err
	}
	if best != nil {
		return best, nil
	}
	if lastErr != nil {
		return nil, fmt.Errorf("download cover from providers: %w", lastErr)
	}
	return nil, errCoverNotFound
}

func downloadCoverFromProviders(ctx context.Context, coverDir string, providers []scrape.Provider, code string) error {
	fetched, err := fetchCoverFromProviders(ctx, coverDir, providers, code)
	if err != nil {
		return err
	}
	return fetched.commit()
}

// fetchedCover is a downloaded cover that has not been moved into place yet.
type fetchedCover struct {
	dir      string
	code     string
	ext      string
	tmp      string
	width    int
	hasWidth bool
	done     bool
}

func (f *fetchedCover) tmpPath() string {
	return f.tmp
}

func (f *fetchedCover) discard() {
	if f == nil || f.done {
		return
	}
	_ = os.Remove(f.tmpPath())
	f.done = true
}

func (f *fetchedCover) commit() error {
	if f == nil {
		return errors.New("nil cover")
	}
	if f.done {
		return errors.New("cover already finalized")
	}
	target := filepath.Join(f.dir, f.code+f.ext)
	removeCoverFiles(f.dir, f.code)
	if err := os.Rename(f.tmpPath(), target); err != nil {
		_ = os.Remove(f.tmpPath())
		return fmt.Errorf("finalize cover: %w", err)
	}
	f.done = true
	return nil
}

func downloadCover(ctx context.Context, coverDir, code, coverURL string, enforceMinWidth bool) error {
	fetched, err := fetchCover(ctx, coverDir, code, coverURL, enforceMinWidth)
	if err != nil {
		return err
	}
	return fetched.commit()
}

func fetchCover(ctx context.Context, coverDir, code, coverURL string, enforceMinWidth bool) (*fetchedCover, error) {
	code = normalizeCode(code)
	if code == "" {
		return nil, errors.New("empty code")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, coverURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build cover request: %w", err)
	}
	setCoverDownloadHeaders(req)
	resp, err := util.DefaultCachedHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("download cover: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound {
			return nil, errCoverNotFound
		}
		return nil, fmt.Errorf("download cover: status %s", resp.Status)
	}

	ext := strings.ToLower(path.Ext(resp.Request.URL.Path))
	if ext == "" || len(ext) > 5 {
		ext = guessExt(resp.Header.Get("Content-Type"))
	}
	if ext == "" {
		ext = ".jpg"
	}

	if err := os.MkdirAll(coverDir, 0o755); err != nil {
		return nil, fmt.Errorf("ensure cover dir: %w", err)
	}
	tmp, err := os.CreateTemp(coverDir, fmt.Sprintf(".%s%s.*.tmp", code, ext))
	if err != nil {
		return nil, fmt.Errorf("create temp: %w", err)
	}
	_ = tmp.Chmod(0o644)
	fetched := &fetchedCover{dir: coverDir, code: code, ext: ext, tmp: tmp.Name()}
	out := tmp
	body, encoded := javdb.DecodeImageBody(resp.Body)
	written, err := io.Copy(out, body)
	if err != nil {
		out.Close()
		fetched.discard()
		return nil, fmt.Errorf("write cover: %w", err)
	}
	if err := out.Close(); err != nil {
		fetched.discard()
		return nil, fmt.Errorf("close cover: %w", err)
	}
	if written < minValidCoverSizeBytes {
		fetched.discard()
		return nil, fmt.Errorf("%w: size %d below minimum %d", errInvalidCover, written, minValidCoverSizeBytes)
	}
	blacklisted, err := isBlacklistedCoverFile(fetched.tmpPath(), written)
	if err != nil {
		fetched.discard()
		return nil, fmt.Errorf("check cover blacklist: %w", err)
	}
	if blacklisted {
		fetched.discard()
		return nil, fmt.Errorf("%w: known placeholder image", errInvalidCover)
	}
	if encoded && !isDecodableCoverFile(fetched.tmpPath()) {
		fetched.discard()
		return nil, fmt.Errorf("%w: file (%d bytes) is not a decodable image", errInvalidCover, written)
	}
	if width, ok := coverImageWidth(fetched.tmpPath()); ok {
		fetched.width, fetched.hasWidth = width, true
		if enforceMinWidth && width < minValidCoverWidth {
			fetched.discard()
			return nil, fmt.Errorf("%w: width %d below minimum %d (likely a thumbnail)", errInvalidCover, width, minValidCoverWidth)
		}
	}
	return fetched, nil
}

func removeCoverFiles(coverDir, code string) {
	code = normalizeCode(code)
	if coverDir == "" || code == "" {
		return
	}
	for _, ext := range knownExts {
		p := filepath.Join(coverDir, code+ext)
		_ = os.Remove(p)
	}
}

func setCoverDownloadHeaders(req *http.Request) {
	util.SetJavImageRequestHeaders(req)
}

var knownExts = []string{".jpg", ".jpeg", ".png", ".webp"}

// DownloadFromURL downloads a user-provided cover URL and replaces any existing cover for code.
func DownloadFromURL(ctx context.Context, coverDir, code, coverURL string) error {
	coverDir = strings.TrimSpace(coverDir)
	code = normalizeCode(code)
	coverURL = strings.TrimSpace(coverURL)
	if coverDir == "" {
		return errors.New("cover dir is not configured")
	}
	if code == "" {
		return errors.New("empty code")
	}
	if coverURL == "" {
		return errors.New("cover url is required")
	}
	u, err := url.Parse(coverURL)
	if err != nil || u == nil || u.Hostname() == "" {
		return errors.New("invalid cover url")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("cover url must be http or https")
	}

	return downloadCover(ctx, coverDir, code, coverURL, false)
}

func normalizeCode(code string) string {
	return strings.ToLower(strings.TrimSpace(code))
}

// FindPath returns the existing cover file path for the given code within dir.
func FindPath(dir, code string) (string, bool) {
	code = normalizeCode(code)
	if code == "" {
		return "", false
	}
	for _, ext := range knownExts {
		p := filepath.Join(dir, code+ext)
		if isValidCoverFile(p) {
			return p, true
		}
	}
	return "", false
}

func isValidCoverFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if info.Size() < minValidCoverSizeBytes {
		return false
	}
	blacklisted, err := isBlacklistedCoverFile(path, info.Size())
	return err == nil && !blacklisted
}

// coverImageWidth reports the pixel width of a decodable image. Non-image
// bytes (used by some tests and unusual providers) return ok=false.
func coverImageWidth(path string) (int, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 {
		return 0, false
	}
	return cfg.Width, true
}

func isDecodableCoverFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	return err == nil && !img.Bounds().Empty()
}

func guessExt(ct string) string {
	ct = strings.ToLower(strings.TrimSpace(ct))
	switch {
	case strings.Contains(ct, "webp"):
		return ".webp"
	case strings.Contains(ct, "png"):
		return ".png"
	case strings.Contains(ct, "jpeg"), strings.Contains(ct, "jpg"):
		return ".jpg"
	default:
		return ""
	}
}

func exists(coverDir, code string) bool {
	_, ok := FindPath(coverDir, code)
	return ok
}
