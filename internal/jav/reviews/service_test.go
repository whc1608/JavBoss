package reviews

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"javboss/internal/models"
)

type memoryReviewStore struct {
	mu         sync.Mutex
	entries    map[string]*models.JavReviewCache
	saves      int
	getErr     error
	saveErr    error
	movieIDErr error
}

func reviewCacheKey(javID int64, sort string, page, pageSize int) string {
	return fmt.Sprintf("%d|%s|%d|%d", javID, sort, page, pageSize)
}

func newMemoryReviewStore() *memoryReviewStore {
	return &memoryReviewStore{entries: map[string]*models.JavReviewCache{}}
}

func (s *memoryReviewStore) GetJavReviewCache(_ context.Context, javID int64, sort string, page, pageSize int) (*models.JavReviewCache, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return nil, s.getErr
	}
	entry, ok := s.entries[reviewCacheKey(javID, sort, page, pageSize)]
	if !ok {
		return nil, nil
	}
	copied := *entry
	return &copied, nil
}

func (s *memoryReviewStore) SaveJavReviewCache(_ context.Context, entry *models.JavReviewCache) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	copied := *entry
	s.entries[reviewCacheKey(entry.JavID, entry.Sort, entry.Page, entry.PageSize)] = &copied
	s.saves++
	return nil
}

func (s *memoryReviewStore) JavReviewMovieID(_ context.Context, javID int64) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.movieIDErr != nil {
		return "", s.movieIDErr
	}
	latest := ""
	var latestAt time.Time
	for _, entry := range s.entries {
		movieID := strings.TrimSpace(entry.JavDBMovieID)
		if entry.JavID != javID || movieID == "" {
			continue
		}
		if latest == "" || entry.FetchedAt.After(latestAt) {
			latest = movieID
			latestAt = entry.FetchedAt
		}
	}
	return latest, nil
}

func (s *memoryReviewStore) saveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves
}

func (s *memoryReviewStore) entry(javID int64, sort string, page, pageSize int) *models.JavReviewCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[reviewCacheKey(javID, sort, page, pageSize)]
	if !ok {
		return nil
	}
	copied := *entry
	return &copied
}

type upstreamCall struct {
	movieID string
	sort    string
	page    int
	limit   int
}

type fakeUpstream struct {
	mu    sync.Mutex
	calls []upstreamCall
	fn    func(ctx context.Context, movieID, sort string, page, limit int) ([]Review, error)
}

func (f *fakeUpstream) FetchReviews(ctx context.Context, movieID, sort string, page, limit int) ([]Review, error) {
	f.mu.Lock()
	f.calls = append(f.calls, upstreamCall{movieID: movieID, sort: sort, page: page, limit: limit})
	fn := f.fn
	f.mu.Unlock()
	if fn == nil {
		return nil, nil
	}
	return fn(ctx, movieID, sort, page, limit)
}

func (f *fakeUpstream) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeUpstream) lastCall() upstreamCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return upstreamCall{}
	}
	return f.calls[len(f.calls)-1]
}

func (f *fakeUpstream) setFn(fn func(ctx context.Context, movieID, sort string, page, limit int) ([]Review, error)) {
	f.mu.Lock()
	f.fn = fn
	f.mu.Unlock()
}

type fakeResolver struct {
	mu    sync.Mutex
	calls []string
	id    string
	err   error
}

func (f *fakeResolver) ResolveMovieID(_ context.Context, code string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, code)
	if f.err != nil {
		return "", f.err
	}
	return f.id, nil
}

func (f *fakeResolver) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func sampleReviews(count int) []Review {
	items := make([]Review, 0, count)
	for index := range count {
		items = append(items, Review{
			ID:         int64(1000 + index),
			Username:   fmt.Sprintf("user%d", index),
			Score:      5,
			Content:    fmt.Sprintf("content %d", index),
			LikesCount: int64(count - index),
			CreatedAt:  "2026-10-29T02:48:07.000Z",
		})
	}
	return items
}

func TestServiceGetCachesSuccessAndRefetchesWhenStale(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	store := newMemoryReviewStore()
	upstream := &fakeUpstream{fn: func(context.Context, string, string, int, int) ([]Review, error) {
		return sampleReviews(2), nil
	}}
	resolver := &fakeResolver{id: "7ynkVJ"}
	service := NewService(ServiceOptions{
		Store:    store,
		Upstream: upstream,
		Resolver: resolver,
		Now:      func() time.Time { return now },
	})
	ctx := context.Background()
	req := Request{JavID: 310, Code: "START-660", Sort: SortHotly, Page: 1, Limit: 2}

	page, err := service.Get(ctx, req)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if page.Page != 1 || page.Limit != 2 || !page.HasMore || page.Source != SourceJavDB {
		t.Fatalf("page = %#v", page)
	}
	if !reflect.DeepEqual(page.Items, sampleReviews(2)) {
		t.Fatalf("items = %#v", page.Items)
	}
	if upstream.callCount() != 1 || resolver.callCount() != 1 || store.saveCount() != 1 {
		t.Fatalf("calls upstream=%d resolver=%d saves=%d, want 1/1/1", upstream.callCount(), resolver.callCount(), store.saveCount())
	}
	if call := upstream.lastCall(); call != (upstreamCall{movieID: "7ynkVJ", sort: SortHotly, page: 1, limit: 2}) {
		t.Fatalf("upstream call = %#v", call)
	}
	entry := store.entry(310, SortHotly, 1, 2)
	if entry == nil {
		t.Fatalf("cache entry was not saved")
	}
	if entry.JavDBMovieID != "7ynkVJ" || !entry.FetchedAt.Equal(now) || entry.PageSize != 2 {
		t.Fatalf("cache entry = %#v", entry)
	}
	var payload cachedPayload
	if err := jsonUnmarshalString(entry.PayloadJSON, &payload); err != nil {
		t.Fatalf("decode payload %q: %v", entry.PayloadJSON, err)
	}
	if !payload.HasMore || len(payload.Items) != 2 {
		t.Fatalf("payload = %#v", payload)
	}

	// Fresh cache is served without touching upstream or the resolver.
	now = now.Add(23 * time.Hour)
	cached, err := service.Get(ctx, req)
	if err != nil {
		t.Fatalf("cached Get: %v", err)
	}
	if !reflect.DeepEqual(cached, page) {
		t.Fatalf("cached page = %#v, want %#v", cached, page)
	}
	if upstream.callCount() != 1 || resolver.callCount() != 1 {
		t.Fatalf("fresh cache hit called upstream=%d resolver=%d", upstream.callCount(), resolver.callCount())
	}

	// After 24 hours the entry is stale and refetched; the stored movie ID is reused.
	now = now.Add(2 * time.Hour)
	if _, err := service.Get(ctx, req); err != nil {
		t.Fatalf("stale Get: %v", err)
	}
	if upstream.callCount() != 2 || resolver.callCount() != 1 || store.saveCount() != 2 {
		t.Fatalf("stale refresh upstream=%d resolver=%d saves=%d, want 2/1/2", upstream.callCount(), resolver.callCount(), store.saveCount())
	}

	// refresh bypasses a fresh cache entry and overwrites it.
	now = now.Add(time.Minute)
	if _, err := service.Get(ctx, Request{JavID: 310, Code: "START-660", Sort: SortHotly, Page: 1, Limit: 2, Refresh: true}); err != nil {
		t.Fatalf("refresh Get: %v", err)
	}
	if upstream.callCount() != 3 || resolver.callCount() != 1 || store.saveCount() != 3 {
		t.Fatalf("refresh upstream=%d resolver=%d saves=%d, want 3/1/3", upstream.callCount(), resolver.callCount(), store.saveCount())
	}
	if entry := store.entry(310, SortHotly, 1, 2); entry == nil || !entry.FetchedAt.Equal(now) {
		t.Fatalf("refreshed cache entry = %#v", entry)
	}
}

func TestServiceGetComputesHasMoreFromLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limit   int
		items   int
		hasMore bool
	}{
		{name: "full page", limit: 5, items: 5, hasMore: true},
		{name: "partial page", limit: 5, items: 4, hasMore: false},
		{name: "single item page", limit: 1, items: 1, hasMore: true},
		{name: "empty page", limit: 20, items: 0, hasMore: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &fakeUpstream{fn: func(context.Context, string, string, int, int) ([]Review, error) {
				return sampleReviews(tc.items), nil
			}}
			service := NewService(ServiceOptions{
				Store:    newMemoryReviewStore(),
				Upstream: upstream,
				Resolver: &fakeResolver{id: "7ynkVJ"},
			})
			page, err := service.Get(context.Background(), Request{JavID: 310, Code: "START-660", Sort: SortRecently, Page: 1, Limit: tc.limit})
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if page.Items == nil {
				t.Fatalf("items = nil, want non-nil slice")
			}
			if len(page.Items) != tc.items || page.HasMore != tc.hasMore {
				t.Fatalf("page items=%d has_more=%t, want %d/%t", len(page.Items), page.HasMore, tc.items, tc.hasMore)
			}
		})
	}
}

func TestServiceGetCachesEmptyResultBriefly(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	store := newMemoryReviewStore()
	upstream := &fakeUpstream{fn: func(context.Context, string, string, int, int) ([]Review, error) {
		return nil, nil
	}}
	service := NewService(ServiceOptions{
		Store:    store,
		Upstream: upstream,
		Resolver: &fakeResolver{id: "7ynkVJ"},
		Now:      func() time.Time { return now },
	})
	req := Request{JavID: 310, Code: "START-660", Sort: SortHotly, Page: 1, Limit: 20}

	page, err := service.Get(context.Background(), req)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if page.Items == nil || len(page.Items) != 0 || page.HasMore {
		t.Fatalf("empty page = %#v", page)
	}
	entry := store.entry(310, SortHotly, 1, 20)
	if entry == nil || entry.PayloadJSON != `{"items":[],"has_more":false}` {
		t.Fatalf("empty cache payload = %#v", entry)
	}

	now = now.Add(5 * time.Minute)
	if _, err := service.Get(context.Background(), req); err != nil {
		t.Fatalf("cached empty Get: %v", err)
	}
	if upstream.callCount() != 1 {
		t.Fatalf("empty result within TTL called upstream %d times, want 1", upstream.callCount())
	}

	// Empty pages expire quickly so transient upstream gaps are retried.
	now = now.Add(6 * time.Minute)
	if _, err := service.Get(context.Background(), req); err != nil {
		t.Fatalf("expired empty Get: %v", err)
	}
	if upstream.callCount() != 2 {
		t.Fatalf("expired empty result called upstream %d times, want 2", upstream.callCount())
	}
}

func TestServiceGetDoesNotCacheFailures(t *testing.T) {
	store := newMemoryReviewStore()
	upstream := &fakeUpstream{}
	upstream.setFn(func(context.Context, string, string, int, int) ([]Review, error) {
		return nil, errors.New("upstream exploded")
	})
	service := NewService(ServiceOptions{Store: store, Upstream: upstream, Resolver: &fakeResolver{id: "7ynkVJ"}})
	req := Request{JavID: 310, Code: "START-660", Sort: SortHotly, Page: 1, Limit: 20}

	if _, err := service.Get(context.Background(), req); err == nil || !strings.Contains(err.Error(), "upstream exploded") {
		t.Fatalf("Get error = %v, want upstream failure", err)
	}
	if store.saveCount() != 0 || store.entry(310, SortHotly, 1, 20) != nil {
		t.Fatalf("failed fetch was cached: saves=%d", store.saveCount())
	}

	upstream.setFn(func(context.Context, string, string, int, int) ([]Review, error) {
		return sampleReviews(1), nil
	})
	page, err := service.Get(context.Background(), req)
	if err != nil {
		t.Fatalf("retry Get: %v", err)
	}
	if len(page.Items) != 1 || store.saveCount() != 1 || upstream.callCount() != 2 {
		t.Fatalf("retry page=%#v saves=%d calls=%d", page, store.saveCount(), upstream.callCount())
	}
}

func TestServiceGetToleratesCacheErrors(t *testing.T) {
	store := newMemoryReviewStore()
	store.getErr = errors.New("cache read failed")
	store.saveErr = errors.New("cache write failed")
	upstream := &fakeUpstream{fn: func(context.Context, string, string, int, int) ([]Review, error) {
		return sampleReviews(1), nil
	}}
	service := NewService(ServiceOptions{Store: store, Upstream: upstream, Resolver: &fakeResolver{id: "7ynkVJ"}})
	page, err := service.Get(context.Background(), Request{JavID: 310, Code: "START-660", Sort: SortHotly, Page: 1, Limit: 20})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(page.Items) != 1 || upstream.callCount() != 1 {
		t.Fatalf("page=%#v calls=%d", page, upstream.callCount())
	}
}

func TestServiceGetResolverErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("movie not found", func(t *testing.T) {
		upstream := &fakeUpstream{}
		resolver := &fakeResolver{err: fmt.Errorf("%w: code=UNKNOWN-001", ErrMovieNotFound)}
		service := NewService(ServiceOptions{Store: newMemoryReviewStore(), Upstream: upstream, Resolver: resolver})
		_, err := service.Get(ctx, Request{JavID: 310, Code: "UNKNOWN-001", Sort: SortHotly, Page: 1, Limit: 20})
		if !errors.Is(err, ErrMovieNotFound) {
			t.Fatalf("Get error = %v, want ErrMovieNotFound", err)
		}
		if upstream.callCount() != 0 {
			t.Fatalf("upstream called %d times after resolution failure", upstream.callCount())
		}
	})
	t.Run("resolution unavailable", func(t *testing.T) {
		upstream := &fakeUpstream{}
		resolver := &fakeResolver{err: errors.New("javdb unreachable")}
		service := NewService(ServiceOptions{Store: newMemoryReviewStore(), Upstream: upstream, Resolver: resolver})
		if _, err := service.Get(ctx, Request{JavID: 310, Code: "START-660", Sort: SortHotly, Page: 1, Limit: 20}); err == nil || !strings.Contains(err.Error(), "javdb unreachable") {
			t.Fatalf("Get error = %v, want resolution failure", err)
		}
		if upstream.callCount() != 0 {
			t.Fatalf("upstream called %d times after resolution failure", upstream.callCount())
		}
	})
	t.Run("missing code", func(t *testing.T) {
		resolver := &fakeResolver{id: "7ynkVJ"}
		service := NewService(ServiceOptions{Store: newMemoryReviewStore(), Upstream: &fakeUpstream{}, Resolver: resolver})
		if _, err := service.Get(ctx, Request{JavID: 310, Code: "  ", Sort: SortHotly, Page: 1, Limit: 20}); !errors.Is(err, ErrMovieNotFound) {
			t.Fatalf("Get error = %v, want ErrMovieNotFound", err)
		}
		if resolver.callCount() != 0 {
			t.Fatalf("resolver called for empty code")
		}
	})
}

func TestServiceGetReusesStoredMovieIDAndRejectsBadPayload(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	store := newMemoryReviewStore()
	seeded := &models.JavReviewCache{
		JavID: 310, Sort: SortHotly, Page: 1, PageSize: 20,
		JavDBMovieID: "7ynkVJ",
		PayloadJSON:  `{"items":[{"id":1,"username":"u","score":5,"content":"c","likes_count":1,"created_at":"t"}],"has_more":false}`,
		FetchedAt:    now.Add(-48 * time.Hour),
	}
	if err := store.SaveJavReviewCache(context.Background(), seeded); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	upstream := &fakeUpstream{fn: func(context.Context, string, string, int, int) ([]Review, error) {
		return sampleReviews(1), nil
	}}
	resolver := &fakeResolver{id: "should-not-be-used"}
	service := NewService(ServiceOptions{Store: store, Upstream: upstream, Resolver: resolver, Now: func() time.Time { return now }})

	page, err := service.Get(context.Background(), Request{JavID: 310, Code: "START-660", Sort: SortRecently, Page: 2, Limit: 10})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(page.Items) != 1 || page.Page != 2 || page.Limit != 10 {
		t.Fatalf("page = %#v", page)
	}
	if resolver.callCount() != 0 {
		t.Fatalf("resolver called %d times, want stored movie ID reused", resolver.callCount())
	}
	if call := upstream.lastCall(); call.movieID != "7ynkVJ" || call.sort != SortRecently || call.page != 2 || call.limit != 10 {
		t.Fatalf("upstream call = %#v", call)
	}

	// A corrupted payload is treated as a cache miss even inside the TTL.
	corrupt := &models.JavReviewCache{
		JavID: 310, Sort: SortHotly, Page: 1, PageSize: 20,
		JavDBMovieID: "7ynkVJ", PayloadJSON: "not-json", FetchedAt: now,
	}
	if err := store.SaveJavReviewCache(context.Background(), corrupt); err != nil {
		t.Fatalf("seed corrupt cache: %v", err)
	}
	before := upstream.callCount()
	if _, err := service.Get(context.Background(), Request{JavID: 310, Code: "START-660", Sort: SortHotly, Page: 1, Limit: 20}); err != nil {
		t.Fatalf("Get with corrupt cache: %v", err)
	}
	if upstream.callCount() != before+1 {
		t.Fatalf("corrupt cache did not refetch: calls %d -> %d", before, upstream.callCount())
	}
}

func TestServiceGetRejectsInvalidPageRequest(t *testing.T) {
	service := NewService(ServiceOptions{Store: newMemoryReviewStore(), Upstream: &fakeUpstream{}, Resolver: &fakeResolver{id: "7ynkVJ"}})
	for _, req := range []Request{
		{JavID: 310, Code: "START-660", Sort: SortHotly, Page: 0, Limit: 20},
		{JavID: 310, Code: "START-660", Sort: SortHotly, Page: 1, Limit: 0},
	} {
		if _, err := service.Get(context.Background(), req); err == nil {
			t.Fatalf("Get(%+v) succeeded, want validation error", req)
		}
	}
}

func TestServiceGetCoalescesConcurrentFetches(t *testing.T) {
	store := newMemoryReviewStore()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	upstream := &fakeUpstream{}
	upstream.setFn(func(context.Context, string, string, int, int) ([]Review, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return sampleReviews(1), nil
	})
	service := NewService(ServiceOptions{Store: store, Upstream: upstream, Resolver: &fakeResolver{id: "7ynkVJ"}})
	req := Request{JavID: 310, Code: "START-660", Sort: SortHotly, Page: 1, Limit: 20}

	type result struct {
		page *Page
		err  error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			page, err := service.Get(context.Background(), req)
			results <- result{page: page, err: err}
		}()
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatalf("upstream fetch never started")
	}
	// Give the second caller time to join the in-flight fetch.
	time.Sleep(50 * time.Millisecond)
	close(release)
	var pages []*Page
	for range 2 {
		res := <-results
		if res.err != nil {
			t.Fatalf("Get: %v", res.err)
		}
		pages = append(pages, res.page)
	}
	if upstream.callCount() != 1 {
		t.Fatalf("concurrent fetches called upstream %d times, want 1", upstream.callCount())
	}
	if len(pages[0].Items) != 1 || len(pages[1].Items) != 1 {
		t.Fatalf("pages = %#v / %#v", pages[0], pages[1])
	}
	if store.saveCount() != 1 {
		t.Fatalf("saves = %d, want 1", store.saveCount())
	}
}

func jsonUnmarshalString(raw string, target any) error {
	return json.Unmarshal([]byte(raw), target)
}
