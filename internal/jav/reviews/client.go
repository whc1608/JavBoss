package reviews

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"javboss/internal/common"
	"javboss/internal/common/logging"
	"javboss/internal/util"
)

const (
	appRequestInterval = 500 * time.Millisecond
	deviceTimeout      = 15 * time.Second
	reviewsTimeout     = 20 * time.Second
	maxResponseBytes   = 4 << 20

	// deviceFilePath is relative to the application's data directory.
	deviceFilePath = "cache/javdb-app-device.json"
)

// ErrMovieNotFound reports that a code has no unambiguous JavDB movie page.
var ErrMovieNotFound = errors.New("javdb movie not found")

// upstreamError carries a rejected or failed JavDB app API response.
type upstreamError struct {
	Status  int
	Action  string
	Message string
}

func (e *upstreamError) Error() string {
	detail := strings.TrimSpace(strings.Join([]string{e.Action, e.Message}, " "))
	if detail == "" {
		return fmt.Sprintf("javdb app api status %d", e.Status)
	}
	return fmt.Sprintf("javdb app api status %d: %s", e.Status, detail)
}

// Review is one normalized JavDB short review.
type Review struct {
	ID         int64  `json:"id"`
	Username   string `json:"username"`
	Score      int    `json:"score"`
	Content    string `json:"content"`
	LikesCount int64  `json:"likes_count"`
	CreatedAt  string `json:"created_at"`
}

// Device is the app device identity used to sign review requests.
type Device struct {
	DeviceID     string `json:"device_id"`
	DeviceSecret string `json:"device_secret"`
}

// Client talks to the JavDB app API. Device credentials are cached in memory
// and persisted to devicePath so restarts reuse the same registration.
type Client struct {
	httpClient *http.Client
	baseURL    string
	devicePath string
	limiter    *requestLimiter
	now        func() time.Time

	deviceMu   sync.Mutex
	device     *Device
	registerMu sync.Mutex
}

// requestLimiter spaces request starts so the app API is not hammered.
type requestLimiter struct {
	mu       sync.Mutex
	next     time.Time
	interval time.Duration
}

func (l *requestLimiter) wait(ctx context.Context) error {
	if l == nil || l.interval <= 0 {
		return ctx.Err()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		now := time.Now()
		if !now.Before(l.next) {
			l.next = now.Add(l.interval)
			l.mu.Unlock()
			return nil
		}
		delay := time.Until(l.next)
		l.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// NewClient creates an app API client. An empty baseURL selects the production
// origin, a nil httpClient selects the application's proxy-aware client and an
// empty devicePath keeps device credentials in memory only.
func NewClient(httpClient *http.Client, baseURL, devicePath string) *Client {
	if httpClient == nil {
		httpClient = util.NewHTTPClient(reviewsTimeout)
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = appBaseURL
	}
	return &Client{
		httpClient: httpClient,
		baseURL:    baseURL,
		devicePath: strings.TrimSpace(devicePath),
		limiter:    &requestLimiter{interval: appRequestInterval},
		now:        time.Now,
	}
}

// DefaultDevicePath returns the credential file next to the configured database.
func DefaultDevicePath() string {
	cfg := common.CurrentConfig()
	if cfg == nil {
		return ""
	}
	base := filepath.Dir(cfg.DatabasePath)
	if base == "" || base == "." {
		return ""
	}
	return filepath.Join(base, filepath.FromSlash(deviceFilePath))
}

var (
	defaultClientOnce sync.Once
	defaultClient     *Client
)

// DefaultClient returns the shared production client.
func DefaultClient() *Client {
	defaultClientOnce.Do(func() {
		defaultClient = NewClient(util.NewHTTPClient(reviewsTimeout), appBaseURL, DefaultDevicePath())
	})
	return defaultClient
}

func (c *Client) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// FetchReviews returns one page of short reviews for a JavDB movie ID.
func (c *Client) FetchReviews(ctx context.Context, movieID, sort string, page, limit int) ([]Review, error) {
	movieID = strings.TrimSpace(movieID)
	if movieID == "" {
		return nil, fmt.Errorf("javdb reviews: %w", ErrMovieNotFound)
	}
	device, err := c.ensureDevice(ctx)
	if err != nil {
		return nil, fmt.Errorf("javdb reviews device: %w", err)
	}
	items, err := c.fetchReviewsWithDevice(ctx, device, movieID, sort, page, limit)
	if err != nil && isDeviceRejected(err) {
		logging.Info("javdb reviews: device rejected, registering a new device")
		c.invalidateDevice(device)
		fresh, registerErr := c.ensureDevice(ctx)
		if registerErr != nil {
			return nil, fmt.Errorf("javdb reviews device: %w", registerErr)
		}
		items, err = c.fetchReviewsWithDevice(ctx, fresh, movieID, sort, page, limit)
	}
	if err != nil {
		return nil, err
	}
	return items, nil
}

func (c *Client) fetchReviewsWithDevice(ctx context.Context, device *Device, movieID, sort string, page, limit int) ([]Review, error) {
	ctx, cancel := context.WithTimeout(ctx, reviewsTimeout)
	defer cancel()

	path := "/api/v1/movies/" + url.PathEscape(movieID) + "/reviews"
	query := url.Values{
		"sort_by": {sort},
		"page":    {strconv.Itoa(page)},
		"limit":   {strconv.Itoa(limit)},
	}.Encode()
	if err := c.limiter.wait(ctx); err != nil {
		return nil, err
	}
	ts := c.currentTime().Unix()
	nonce := newNonce()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path+"?"+query, nil)
	if err != nil {
		return nil, fmt.Errorf("javdb reviews build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-JD-Device", device.DeviceID)
	req.Header.Set("X-JD-Ts", strconv.FormatInt(ts, 10))
	req.Header.Set("X-JD-Nonce", nonce)
	req.Header.Set("X-JD-Sign", signDeviceRequest(device.DeviceSecret, http.MethodGet, path, query, sha256Hex(nil), ts, nonce, device.DeviceID))

	started := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("javdb reviews request: %w", err)
	}
	defer resp.Body.Close()
	body, err := readLimitedBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("javdb reviews read response: %w", err)
	}
	logging.Info("javdb reviews: movie=%s sort=%s page=%d limit=%d status=%d bytes=%d elapsed=%s",
		movieID, sort, page, limit, resp.StatusCode, len(body), time.Since(started).Round(time.Millisecond))
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrMovieNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &upstreamError{Status: resp.StatusCode, Message: fmt.Sprintf("reviews http %d", resp.StatusCode)}
	}
	envelope, err := parseEnvelope(body)
	if err != nil {
		return nil, err
	}
	if !envelope.success() {
		return nil, &upstreamError{Status: resp.StatusCode, Action: envelope.Action, Message: envelope.Message}
	}
	var data struct {
		Reviews []wireReview `json:"reviews"`
	}
	if len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		if err := json.Unmarshal(envelope.Data, &data); err != nil {
			return nil, fmt.Errorf("javdb reviews decode data: %w", err)
		}
	}
	items := make([]Review, 0, len(data.Reviews))
	for _, raw := range data.Reviews {
		items = append(items, raw.review())
	}
	return items, nil
}

func (c *Client) ensureDevice(ctx context.Context) (*Device, error) {
	if device := c.loadDevice(); device != nil {
		return device, nil
	}
	c.registerMu.Lock()
	defer c.registerMu.Unlock()
	if device := c.loadDevice(); device != nil {
		return device, nil
	}
	device, err := c.registerDevice(ctx)
	if err != nil {
		return nil, err
	}
	c.storeDevice(device)
	logging.Info("javdb reviews: registered app device")
	return device, nil
}

func (c *Client) registerDevice(ctx context.Context) (*Device, error) {
	ctx, cancel := context.WithTimeout(ctx, deviceTimeout)
	defer cancel()
	if err := c.limiter.wait(ctx); err != nil {
		return nil, err
	}
	ts := c.currentTime().Unix()
	nonce := newNonce()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+deviceRegisterPath, strings.NewReader(deviceRegisterBody))
	if err != nil {
		return nil, fmt.Errorf("javdb reviews build device request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JD-Key", appKey)
	req.Header.Set("X-JD-Ts", strconv.FormatInt(ts, 10))
	req.Header.Set("X-JD-Nonce", nonce)
	req.Header.Set("X-JD-Sign", signDeviceRegistration(deviceRegisterBody, ts, nonce))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("javdb reviews register request: %w", err)
	}
	defer resp.Body.Close()
	body, err := readLimitedBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("javdb reviews read device response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &upstreamError{Status: resp.StatusCode, Message: fmt.Sprintf("device registration http %d", resp.StatusCode)}
	}
	envelope, err := parseEnvelope(body)
	if err != nil {
		return nil, err
	}
	if !envelope.success() {
		return nil, &upstreamError{Status: resp.StatusCode, Action: envelope.Action, Message: envelope.Message}
	}
	var data struct {
		DeviceID     string `json:"device_id"`
		DeviceSecret string `json:"device_secret"`
	}
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return nil, fmt.Errorf("javdb reviews decode device response: %w", err)
	}
	if strings.TrimSpace(data.DeviceID) == "" || strings.TrimSpace(data.DeviceSecret) == "" {
		return nil, errors.New("javdb reviews device registration returned empty credentials")
	}
	return &Device{DeviceID: data.DeviceID, DeviceSecret: data.DeviceSecret}, nil
}

// loadDevice returns the cached device, restoring it from disk when needed.
func (c *Client) loadDevice() *Device {
	c.deviceMu.Lock()
	defer c.deviceMu.Unlock()
	if c.device != nil {
		cached := *c.device
		return &cached
	}
	if c.devicePath == "" {
		return nil
	}
	data, err := os.ReadFile(c.devicePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logging.Error("javdb reviews read device file: %v", err)
		}
		return nil
	}
	var stored Device
	if err := json.Unmarshal(data, &stored); err != nil || strings.TrimSpace(stored.DeviceID) == "" || strings.TrimSpace(stored.DeviceSecret) == "" {
		logging.Error("javdb reviews ignore invalid device file %s", c.devicePath)
		return nil
	}
	c.device = &stored
	cached := stored
	return &cached
}

func (c *Client) storeDevice(device *Device) {
	c.deviceMu.Lock()
	c.device = device
	c.deviceMu.Unlock()
	if c.devicePath == "" || device == nil {
		return
	}
	data, err := json.Marshal(device)
	if err != nil {
		logging.Error("javdb reviews encode device: %v", err)
		return
	}
	if dir := filepath.Dir(c.devicePath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logging.Error("javdb reviews create device dir: %v", err)
			return
		}
	}
	if err := os.WriteFile(c.devicePath, data, 0o600); err != nil {
		logging.Error("javdb reviews write device file: %v", err)
	}
}

// invalidateDevice forgets a rejected device so the next request registers anew.
func (c *Client) invalidateDevice(device *Device) {
	c.deviceMu.Lock()
	matched := c.device != nil && (device == nil || c.device.DeviceID == device.DeviceID)
	if matched {
		c.device = nil
	}
	c.deviceMu.Unlock()
	if !matched || c.devicePath == "" {
		return
	}
	if err := os.Remove(c.devicePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		logging.Error("javdb reviews remove device file: %v", err)
	}
}

func isDeviceRejected(err error) bool {
	var upstream *upstreamError
	if !errors.As(err, &upstream) {
		return false
	}
	if upstream.Status == http.StatusUnauthorized || upstream.Status == http.StatusForbidden {
		return true
	}
	detail := strings.ToLower(upstream.Action + " " + upstream.Message)
	return strings.Contains(detail, "device")
}

func readLimitedBody(reader io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxResponseBytes {
		return nil, errors.New("response too large")
	}
	return body, nil
}

type apiEnvelope struct {
	Success json.RawMessage `json:"success"`
	Action  string          `json:"action"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// success reports whether the app API accepted the request. success may be a
// number, boolean or string; older responses omit it and carry data instead.
func (e apiEnvelope) success() bool {
	raw := strings.TrimSpace(string(e.Success))
	if raw == "" || raw == "null" {
		return len(e.Data) > 0 && string(e.Data) != "null"
	}
	raw = strings.Trim(raw, `"`)
	return raw == "1" || strings.EqualFold(raw, "true")
}

func parseEnvelope(body []byte) (apiEnvelope, error) {
	var envelope apiEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return apiEnvelope{}, fmt.Errorf("javdb reviews decode response: %w", err)
	}
	return envelope, nil
}

// flexInt64 accepts JSON numbers, numeric strings and null.
type flexInt64 int64

func (v *flexInt64) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" {
		*v = 0
		return nil
	}
	number := raw
	if strings.HasPrefix(raw, `"`) {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		number = strings.TrimSpace(text)
		if number == "" {
			*v = 0
			return nil
		}
	}
	if parsed, err := strconv.ParseInt(number, 10, 64); err == nil {
		*v = flexInt64(parsed)
		return nil
	}
	parsed, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return fmt.Errorf("invalid integer value %s", raw)
	}
	*v = flexInt64(int64(parsed))
	return nil
}

type wireReview struct {
	ID         flexInt64 `json:"id"`
	Username   string    `json:"username"`
	Score      flexInt64 `json:"score"`
	Content    string    `json:"content"`
	LikesCount flexInt64 `json:"likes_count"`
	CreatedAt  string    `json:"created_at"`
}

func (w wireReview) review() Review {
	return Review{
		ID:         int64(w.ID),
		Username:   w.Username,
		Score:      int(w.Score),
		Content:    w.Content,
		LikesCount: int64(w.LikesCount),
		CreatedAt:  w.CreatedAt,
	}
}
