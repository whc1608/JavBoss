package reviews

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestClient(t *testing.T, handler http.Handler, devicePath string) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := NewClient(server.Client(), server.URL, devicePath)
	client.limiter = &requestLimiter{}
	now := fixedClock()
	client.now = func() time.Time { return now }
	return client
}

func fixedClock() time.Time { return time.Unix(1700000000, 0) }

func writeDeviceFile(t *testing.T, deviceID, deviceSecret string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cache", "javdb-app-device.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create device dir: %v", err)
	}
	data, err := json.Marshal(Device{DeviceID: deviceID, DeviceSecret: deviceSecret})
	if err != nil {
		t.Fatalf("encode device: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write device file: %v", err)
	}
	return path
}

func TestClientRegistersDeviceAndFetchesReviews(t *testing.T) {
	var (
		mu             sync.Mutex
		registrations  int
		reviewRequests int
		deviceID       = "zgderkluz0.testdevice"
		deviceSecret   = "test-secret"
	)
	const sampleReviews = `{"success":1,"action":null,"message":null,"data":{"reviews":[` +
		`{"id":259219136,"user_id":31832,"username":"longgong","watched_count":33,"score":5,"content":"很好看","likes_count":273,"liked":false,"created_at":"2026-10-29T02:48:07.000Z"},` +
		`{"id":256308054,"username":"liuyuexi","score":4,"content":"第二條","likes_count":12,"created_at":"2026-10-13T02:31:40.000Z"}` +
		`]}}`

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/devices":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read device body: %v", err)
				http.Error(w, "read error", http.StatusBadRequest)
				return
			}
			ts, err := strconv.ParseInt(r.Header.Get("X-JD-Ts"), 10, 64)
			if err != nil {
				t.Errorf("device X-JD-Ts = %q: %v", r.Header.Get("X-JD-Ts"), err)
			}
			nonce := r.Header.Get("X-JD-Nonce")
			if len(nonce) != appNonceLength {
				t.Errorf("device X-JD-Nonce = %q, want %d characters", nonce, appNonceLength)
			}
			if got := r.Header.Get("X-JD-Key"); got != appKey {
				t.Errorf("device X-JD-Key = %q, want %q", got, appKey)
			}
			if got := r.Header.Get("X-JD-Sign"); got != signDeviceRegistration(string(body), ts, nonce) {
				t.Errorf("device X-JD-Sign = %q, does not match body signature", got)
			}
			if string(body) != deviceRegisterBody {
				t.Errorf("device body = %s, want %s", body, deviceRegisterBody)
			}
			if got := r.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("device Content-Type = %q", got)
			}
			mu.Lock()
			registrations++
			mu.Unlock()
			writeJSON(t, w, `{"success":1,"data":{"device_id":"`+deviceID+`","device_secret":"`+deviceSecret+`"}}`)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/movies/7ynkVJ/reviews":
			ts, err := strconv.ParseInt(r.Header.Get("X-JD-Ts"), 10, 64)
			if err != nil {
				t.Errorf("reviews X-JD-Ts = %q: %v", r.Header.Get("X-JD-Ts"), err)
			}
			nonce := r.Header.Get("X-JD-Nonce")
			wantSign := signDeviceRequest(deviceSecret, http.MethodGet, r.URL.Path, r.URL.RawQuery, sha256Hex(nil), ts, nonce, deviceID)
			if got := r.Header.Get("X-JD-Sign"); got != wantSign {
				t.Errorf("reviews X-JD-Sign = %q, want %q (query %q)", got, wantSign, r.URL.RawQuery)
			}
			if got := r.Header.Get("X-JD-Device"); got != deviceID {
				t.Errorf("reviews X-JD-Device = %q, want %q", got, deviceID)
			}
			if r.URL.RawQuery != "limit=20&page=1&sort_by=hotly" {
				t.Errorf("reviews query = %q", r.URL.RawQuery)
			}
			mu.Lock()
			reviewRequests++
			mu.Unlock()
			_, _ = io.WriteString(w, sampleReviews)

		default:
			t.Errorf("unexpected upstream request %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
			http.NotFound(w, r)
		}
	})

	devicePath := filepath.Join(t.TempDir(), "cache", "javdb-app-device.json")
	client := newTestClient(t, handler, devicePath)
	items, err := client.FetchReviews(context.Background(), "7ynkVJ", SortHotly, 1, 20)
	if err != nil {
		t.Fatalf("FetchReviews: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("reviews count = %d, want 2", len(items))
	}
	wantFirst := Review{ID: 259219136, Username: "longgong", Score: 5, Content: "很好看", LikesCount: 273, CreatedAt: "2026-10-29T02:48:07.000Z"}
	if items[0] != wantFirst {
		t.Fatalf("first review = %#v, want %#v", items[0], wantFirst)
	}
	if items[1].ID != 256308054 || items[1].Score != 4 || items[1].LikesCount != 12 {
		t.Fatalf("second review = %#v", items[1])
	}

	data, err := os.ReadFile(devicePath)
	if err != nil {
		t.Fatalf("read stored device: %v", err)
	}
	var stored Device
	if err := json.Unmarshal(data, &stored); err != nil || stored.DeviceID != deviceID || stored.DeviceSecret != deviceSecret {
		t.Fatalf("stored device = %s (err %v)", data, err)
	}

	// A restarted client reuses the persisted device instead of registering again.
	restarted := newTestClient(t, handler, devicePath)
	if _, err := restarted.FetchReviews(context.Background(), "7ynkVJ", SortHotly, 1, 20); err != nil {
		t.Fatalf("restarted FetchReviews: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if registrations != 1 {
		t.Fatalf("registrations = %d, want 1", registrations)
	}
	if reviewRequests != 2 {
		t.Fatalf("review requests = %d, want 2", reviewRequests)
	}
}

func TestClientReregistersRejectedDevice(t *testing.T) {
	var (
		mu            sync.Mutex
		registrations int
	)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/devices":
			mu.Lock()
			registrations++
			index := registrations
			mu.Unlock()
			writeJSON(t, w, `{"success":"1","data":{"device_id":"device-`+strconv.Itoa(index)+`","device_secret":"secret-`+strconv.Itoa(index)+`"}}`)
		case "/api/v1/movies/7ynkVJ/reviews":
			if got := r.Header.Get("X-JD-Device"); got == "device-0" {
				_, _ = io.WriteString(w, `{"success":0,"action":"InvalidDevice","message":"device expired"}`)
				return
			}
			if got := r.Header.Get("X-JD-Device"); got != "device-1" {
				t.Errorf("reviews device = %q, want device-1", got)
			}
			if got := r.Header.Get("X-JD-Sign"); got != signDeviceRequest("secret-1", http.MethodGet, r.URL.Path, r.URL.RawQuery, sha256Hex(nil), mustParseInt(t, r.Header.Get("X-JD-Ts")), r.Header.Get("X-JD-Nonce"), "device-1") {
				t.Errorf("reviews X-JD-Sign = %q does not use the refreshed device secret", got)
			}
			writeJSON(t, w, `{"success":true,"data":{"reviews":[{"id":1,"username":"u","score":5,"content":"c","likes_count":1,"created_at":"2026-01-01T00:00:00.000Z"}]}}`)
		default:
			http.NotFound(w, r)
		}
	})
	client := newTestClient(t, handler, writeDeviceFile(t, "device-0", "secret-0"))
	items, err := client.FetchReviews(context.Background(), "7ynkVJ", SortRecently, 2, 5)
	if err != nil {
		t.Fatalf("FetchReviews: %v", err)
	}
	if len(items) != 1 || items[0].ID != 1 {
		t.Fatalf("reviews = %#v", items)
	}
	if _, err := client.FetchReviews(context.Background(), "7ynkVJ", SortRecently, 2, 5); err != nil {
		t.Fatalf("second FetchReviews: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if registrations != 1 {
		t.Fatalf("registrations = %d, want 1", registrations)
	}
}

func TestClientReviewResponseVariants(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		wantLen     int
		wantFirstID int64
		wantErr     string
		wantNotFind bool
	}{
		{
			name:        "numeric success",
			status:      http.StatusOK,
			body:        `{"success":1,"data":{"reviews":[{"id":259219136,"username":"longgong","score":5,"content":"hi","likes_count":273,"created_at":"2026-10-29T02:48:07.000Z"}]}}`,
			wantLen:     1,
			wantFirstID: 259219136,
		},
		{
			name:    "boolean success",
			status:  http.StatusOK,
			body:    `{"success":true,"data":{"reviews":[{"id":7,"username":"u","score":"4","content":null,"likes_count":"12","created_at":"t"}]}}`,
			wantLen: 1, wantFirstID: 7,
		},
		{
			name:    "string success",
			status:  http.StatusOK,
			body:    `{"success":"1","data":{"reviews":[]}}`,
			wantLen: 0,
		},
		{
			name:    "missing success with data",
			status:  http.StatusOK,
			body:    `{"data":{"reviews":null}}`,
			wantLen: 0,
		},
		{
			name:    "rejected action",
			status:  http.StatusOK,
			body:    `{"success":0,"action":"RateLimited","message":"too many requests"}`,
			wantErr: "RateLimited too many requests",
		},
		{
			name:    "rejected false",
			status:  http.StatusOK,
			body:    `{"success":false,"action":"Forbidden","message":"nope"}`,
			wantErr: "Forbidden nope",
		},
		{
			name:    "server error",
			status:  http.StatusInternalServerError,
			body:    `{"success":0}`,
			wantErr: "status 500",
		},
		{
			name:        "not found",
			status:      http.StatusNotFound,
			body:        `not found`,
			wantNotFind: true,
		},
		{
			name:    "invalid json",
			status:  http.StatusOK,
			body:    `<html>oops</html>`,
			wantErr: "decode response",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			client := newTestClient(t, handler, writeDeviceFile(t, "device-1", "secret-1"))
			items, err := client.FetchReviews(context.Background(), "7ynkVJ", SortHotly, 1, 20)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("FetchReviews error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if tc.wantNotFind {
				if !errors.Is(err, ErrMovieNotFound) {
					t.Fatalf("FetchReviews error = %v, want ErrMovieNotFound", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("FetchReviews: %v", err)
			}
			if items == nil {
				t.Fatalf("items = nil, want non-nil slice")
			}
			if len(items) != tc.wantLen {
				t.Fatalf("items len = %d, want %d", len(items), tc.wantLen)
			}
			if tc.wantFirstID != 0 && items[0].ID != tc.wantFirstID {
				t.Fatalf("first id = %d, want %d", items[0].ID, tc.wantFirstID)
			}
			if tc.name == "boolean success" {
				if items[0].Score != 4 || items[0].LikesCount != 12 || items[0].Content != "" {
					t.Fatalf("flexible fields = %#v", items[0])
				}
			}
		})
	}
}

func TestClientRegistrationFailureReturnsError(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"success":0,"action":"Blocked","message":"registration denied"}`)
	})
	client := newTestClient(t, handler, filepath.Join(t.TempDir(), "device.json"))
	if _, err := client.FetchReviews(context.Background(), "7ynkVJ", SortHotly, 1, 20); err == nil || !strings.Contains(err.Error(), "Blocked registration denied") {
		t.Fatalf("FetchReviews error = %v, want registration rejection", err)
	}
}

func TestIsDeviceRejected(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "action mentions device", err: &upstreamError{Status: 200, Action: "InvalidDevice"}, want: true},
		{name: "unauthorized", err: &upstreamError{Status: http.StatusUnauthorized}, want: true},
		{name: "forbidden", err: &upstreamError{Status: http.StatusForbidden}, want: true},
		{name: "other action", err: &upstreamError{Status: 200, Action: "RateLimited"}, want: false},
		{name: "plain error", err: errors.New("device"), want: false},
	} {
		if got := isDeviceRejected(tc.err); got != tc.want {
			t.Fatalf("%s: isDeviceRejected = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

func mustParseInt(t *testing.T, raw string) int64 {
	t.Helper()
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return value
}
