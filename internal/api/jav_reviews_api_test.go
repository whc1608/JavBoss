package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	dbpkg "javboss/internal/db"
	"javboss/internal/jav/reviews"
	"javboss/internal/models"
)

func setupJavReviewsTest(t *testing.T, items ...models.Jav) (*gin.Engine, *gorm.DB, []models.Jav) {
	t.Helper()
	deps := newTestDependencies()
	database, err := dbpkg.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	deps.database = database
	deps.bindDatabase(t)
	t.Cleanup(func() {
		if sqlDB, dbErr := database.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/jav/items/:id/reviews", listJavReviews)
	created := make([]models.Jav, 0, len(items))
	for _, item := range items {
		record := item
		if err := database.Create(&record).Error; err != nil {
			t.Fatalf("create jav %q: %v", item.Code, err)
		}
		created = append(created, record)
	}
	return router, database, created
}

func withJavReviewsHandler(t *testing.T, handler javReviewsHandler) {
	t.Helper()
	previous := javReviewsService
	javReviewsService = handler
	t.Cleanup(func() {
		javReviewsService = previous
	})
}

func serveJavReviewsRequest(router *gin.Engine, target string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, target, nil))
	return recorder
}

func TestJavReviewsRouteRequiresAuth(t *testing.T) {
	deps := newTestDependencies()
	gin.SetMode(gin.TestMode)
	router := NewRouter("", testAuthService(deps, t))
	recorder := performRequest(router, http.MethodGet, "/jav/items/1/reviews", nil, "", nil)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want %d", recorder.Code, http.StatusUnauthorized)
	}
}

func TestListJavReviewsValidatesQuery(t *testing.T) {
	router, _, items := setupJavReviewsTest(t, models.Jav{Code: "START-660"})
	item := items[0]
	serviceCalls := 0
	withJavReviewsHandler(t, func(context.Context, reviews.Request) (*reviews.Page, error) {
		serviceCalls++
		return &reviews.Page{Source: reviews.SourceJavDB}, nil
	})
	base := fmt.Sprintf("/jav/items/%d/reviews", item.ID)
	cases := []struct {
		name        string
		target      string
		wantMessage string
	}{
		{name: "non numeric id", target: "/jav/items/abc/reviews", wantMessage: "JAV 作品 ID 无效"},
		{name: "zero id", target: "/jav/items/0/reviews", wantMessage: "JAV 作品 ID 无效"},
		{name: "negative id", target: "/jav/items/-3/reviews", wantMessage: "JAV 作品 ID 无效"},
		{name: "invalid sort", target: base + "?sort=hot", wantMessage: "短评排序参数无效"},
		{name: "zero page", target: base + "?page=0", wantMessage: "页码参数无效"},
		{name: "negative page", target: base + "?page=-2", wantMessage: "页码参数无效"},
		{name: "non numeric page", target: base + "?page=two", wantMessage: "页码参数无效"},
		{name: "zero limit", target: base + "?limit=0", wantMessage: "每页数量参数无效"},
		{name: "limit over maximum", target: base + "?limit=51", wantMessage: "每页数量参数无效"},
		{name: "non numeric limit", target: base + "?limit=many", wantMessage: "每页数量参数无效"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := serveJavReviewsRequest(router, tc.target)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s, want 400", recorder.Code, recorder.Body.String())
			}
			var body struct {
				ErrorZH string `json:"error_zh"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode error body %q: %v", recorder.Body.String(), err)
			}
			if body.ErrorZH != tc.wantMessage {
				t.Fatalf("error_zh = %q, want %q", body.ErrorZH, tc.wantMessage)
			}
		})
	}
	if serviceCalls != 0 {
		t.Fatalf("review service called %d times for invalid queries", serviceCalls)
	}
}

func TestListJavReviewsReturnsContract(t *testing.T) {
	router, _, items := setupJavReviewsTest(t, models.Jav{Code: "START-660"})
	item := items[0]
	var got reviews.Request
	withJavReviewsHandler(t, func(_ context.Context, req reviews.Request) (*reviews.Page, error) {
		got = req
		return &reviews.Page{
			Items: []reviews.Review{{
				ID:         259219136,
				Username:   "longgong",
				Score:      5,
				Content:    "很好看",
				LikesCount: 273,
				CreatedAt:  "2026-10-29T02:48:07.000Z",
			}},
			Page:    req.Page,
			Limit:   req.Limit,
			HasMore: true,
			Source:  reviews.SourceJavDB,
		}, nil
	})
	recorder := serveJavReviewsRequest(router, fmt.Sprintf("/jav/items/%d/reviews", item.ID))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s, want 200", recorder.Code, recorder.Body.String())
	}
	const wantBody = `{"items":[{"id":259219136,"username":"longgong","score":5,"content":"很好看","likes_count":273,"created_at":"2026-10-29T02:48:07.000Z"}],"page":1,"limit":20,"has_more":true,"source":"javdb"}`
	if recorder.Body.String() != wantBody {
		t.Fatalf("body = %s\nwant   %s", recorder.Body.String(), wantBody)
	}
	if got != (reviews.Request{JavID: item.ID, Code: "START-660", Sort: reviews.SortHotly, Page: 1, Limit: 20}) {
		t.Fatalf("service request = %#v", got)
	}
	if cacheControl := recorder.Header().Get("Cache-Control"); cacheControl != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cacheControl)
	}
}

func TestListJavReviewsParsesQuery(t *testing.T) {
	router, _, items := setupJavReviewsTest(t, models.Jav{Code: "START-660"})
	item := items[0]
	var got reviews.Request
	withJavReviewsHandler(t, func(_ context.Context, req reviews.Request) (*reviews.Page, error) {
		got = req
		return &reviews.Page{Items: []reviews.Review{}, Page: req.Page, Limit: req.Limit, Source: reviews.SourceJavDB}, nil
	})
	base := fmt.Sprintf("/jav/items/%d/reviews", item.ID)
	cases := []struct {
		name     string
		query    string
		wantSort string
		wantPage int
		wantSize int
		refresh  bool
	}{
		{name: "defaults", query: "", wantSort: reviews.SortHotly, wantPage: 1, wantSize: 20},
		{name: "explicit values", query: "?sort=recently&page=4&limit=50&refresh=1", wantSort: reviews.SortRecently, wantPage: 4, wantSize: 50, refresh: true},
		{name: "refresh true", query: "?refresh=true", wantSort: reviews.SortHotly, wantPage: 1, wantSize: 20, refresh: true},
		{name: "refresh zero", query: "?refresh=0", wantSort: reviews.SortHotly, wantPage: 1, wantSize: 20},
		{name: "minimum limit", query: "?limit=1", wantSort: reviews.SortHotly, wantPage: 1, wantSize: 1},
		{name: "trimmed values", query: "?sort=%20hotly%20&page=%202%20&limit=%205%20", wantSort: reviews.SortHotly, wantPage: 2, wantSize: 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := serveJavReviewsRequest(router, base+tc.query)
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s, want 200", recorder.Code, recorder.Body.String())
			}
			want := reviews.Request{JavID: item.ID, Code: "START-660", Sort: tc.wantSort, Page: tc.wantPage, Limit: tc.wantSize, Refresh: tc.refresh}
			if got != want {
				t.Fatalf("service request = %#v, want %#v", got, want)
			}
			var body struct {
				Items   []reviews.Review `json:"items"`
				Page    int              `json:"page"`
				Limit   int              `json:"limit"`
				HasMore bool             `json:"has_more"`
				Source  string           `json:"source"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if body.Items == nil || len(body.Items) != 0 || body.Page != tc.wantPage || body.Limit != tc.wantSize || body.HasMore || body.Source != "javdb" {
				t.Fatalf("body = %s", recorder.Body.String())
			}
		})
	}
}

func TestListJavReviewsEmptyItemsEncodeArray(t *testing.T) {
	router, _, items := setupJavReviewsTest(t, models.Jav{Code: "START-660"})
	withJavReviewsHandler(t, func(context.Context, reviews.Request) (*reviews.Page, error) {
		return &reviews.Page{Items: []reviews.Review{}, Page: 1, Limit: 20, HasMore: false, Source: reviews.SourceJavDB}, nil
	})
	recorder := serveJavReviewsRequest(router, fmt.Sprintf("/jav/items/%d/reviews", items[0].ID))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s, want 200", recorder.Code, recorder.Body.String())
	}
	const wantBody = `{"items":[],"page":1,"limit":20,"has_more":false,"source":"javdb"}`
	if recorder.Body.String() != wantBody {
		t.Fatalf("body = %s, want %s", recorder.Body.String(), wantBody)
	}
}

func TestListJavReviewsErrorResponses(t *testing.T) {
	t.Run("item not found", func(t *testing.T) {
		router, _, _ := setupJavReviewsTest(t, models.Jav{Code: "START-660"})
		calls := 0
		withJavReviewsHandler(t, func(context.Context, reviews.Request) (*reviews.Page, error) {
			calls++
			return &reviews.Page{}, nil
		})
		recorder := serveJavReviewsRequest(router, "/jav/items/99999/reviews")
		if recorder.Code != http.StatusNotFound || calls != 0 {
			t.Fatalf("status = %d calls = %d, body = %s", recorder.Code, calls, recorder.Body.String())
		}
		assertJavReviewsErrorZH(t, recorder, "JAV 作品不存在")
	})

	t.Run("item without code", func(t *testing.T) {
		router, _, items := setupJavReviewsTest(t, models.Jav{Code: ""})
		calls := 0
		withJavReviewsHandler(t, func(context.Context, reviews.Request) (*reviews.Page, error) {
			calls++
			return &reviews.Page{}, nil
		})
		recorder := serveJavReviewsRequest(router, fmt.Sprintf("/jav/items/%d/reviews", items[0].ID))
		if recorder.Code != http.StatusNotFound || calls != 0 {
			t.Fatalf("status = %d calls = %d, body = %s", recorder.Code, calls, recorder.Body.String())
		}
		assertJavReviewsErrorZH(t, recorder, "该条目缺少番号，无法获取 JavDB 短评")
	})

	t.Run("movie mapping not found", func(t *testing.T) {
		router, _, items := setupJavReviewsTest(t, models.Jav{Code: "UNKNOWN-001"})
		withJavReviewsHandler(t, func(context.Context, reviews.Request) (*reviews.Page, error) {
			return nil, fmt.Errorf("%w: code=UNKNOWN-001", reviews.ErrMovieNotFound)
		})
		recorder := serveJavReviewsRequest(router, fmt.Sprintf("/jav/items/%d/reviews", items[0].ID))
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("status = %d, body = %s, want 404", recorder.Code, recorder.Body.String())
		}
		assertJavReviewsErrorZH(t, recorder, "未找到对应的 JavDB 影片")
	})

	t.Run("upstream failure", func(t *testing.T) {
		router, _, items := setupJavReviewsTest(t, models.Jav{Code: "START-660"})
		withJavReviewsHandler(t, func(context.Context, reviews.Request) (*reviews.Page, error) {
			return nil, errors.New("javdb app api status 500")
		})
		recorder := serveJavReviewsRequest(router, fmt.Sprintf("/jav/items/%d/reviews", items[0].ID))
		if recorder.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, body = %s, want 502", recorder.Code, recorder.Body.String())
		}
		assertJavReviewsErrorZH(t, recorder, "获取 JavDB 短评失败，请稍后重试")
	})
}

func assertJavReviewsErrorZH(t *testing.T, recorder *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body struct {
		ErrorZH string `json:"error_zh"`
		ErrorEN string `json:"error_en"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", recorder.Body.String(), err)
	}
	if body.ErrorZH != want || body.ErrorEN == "" {
		t.Fatalf("error body = %s, want error_zh %q with error_en", recorder.Body.String(), want)
	}
}

type stubReviewsCall struct {
	movieID string
	sort    string
	page    int
	limit   int
}

type stubReviewsUpstream struct {
	mu    sync.Mutex
	calls []stubReviewsCall
	fn    func(ctx context.Context, movieID, sort string, page, limit int) ([]reviews.Review, error)
}

func (s *stubReviewsUpstream) FetchReviews(ctx context.Context, movieID, sort string, page, limit int) ([]reviews.Review, error) {
	s.mu.Lock()
	s.calls = append(s.calls, stubReviewsCall{movieID: movieID, sort: sort, page: page, limit: limit})
	fn := s.fn
	s.mu.Unlock()
	if fn == nil {
		return nil, nil
	}
	return fn(ctx, movieID, sort, page, limit)
}

func (s *stubReviewsUpstream) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func (s *stubReviewsUpstream) call(index int) stubReviewsCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[index]
}

type stubReviewsResolver struct {
	mu    sync.Mutex
	calls []string
	id    string
	err   error
}

func (s *stubReviewsResolver) ResolveMovieID(_ context.Context, code string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, code)
	if s.err != nil {
		return "", s.err
	}
	return s.id, nil
}

func (s *stubReviewsResolver) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func TestListJavReviewsCachesServiceAcrossRequests(t *testing.T) {
	router, database, items := setupJavReviewsTest(t, models.Jav{Code: "START-660"})
	item := items[0]
	upstream := &stubReviewsUpstream{}
	upstream.fn = func(_ context.Context, _ string, _ string, _ int, limit int) ([]reviews.Review, error) {
		count := min(limit, 2)
		result := make([]reviews.Review, 0, count)
		for index := range count {
			result = append(result, reviews.Review{
				ID:         int64(1000 + index),
				Username:   fmt.Sprintf("user%d", index),
				Score:      5,
				Content:    fmt.Sprintf("review %d", index),
				LikesCount: int64(count - index),
				CreatedAt:  "2026-10-29T02:48:07.000Z",
			})
		}
		return result, nil
	}
	resolver := &stubReviewsResolver{id: "7ynkVJ"}
	service := reviews.NewService(reviews.ServiceOptions{
		Store:    dbpkg.NewStore(database),
		Upstream: upstream,
		Resolver: resolver,
	})
	withJavReviewsHandler(t, service.Get)
	base := fmt.Sprintf("/jav/items/%d/reviews", item.ID)

	// First request fetches upstream once and writes the cache row.
	first := serveJavReviewsRequest(router, base)
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	var firstBody reviews.Page
	if err := json.Unmarshal(first.Body.Bytes(), &firstBody); err != nil {
		t.Fatalf("decode first body: %v", err)
	}
	if len(firstBody.Items) != 2 || firstBody.HasMore || firstBody.Page != 1 || firstBody.Limit != 20 || firstBody.Source != "javdb" {
		t.Fatalf("first body = %s", first.Body.String())
	}
	if upstream.callCount() != 1 || resolver.callCount() != 1 {
		t.Fatalf("after first request upstream=%d resolver=%d, want 1/1", upstream.callCount(), resolver.callCount())
	}
	if call := upstream.call(0); call != (stubReviewsCall{movieID: "7ynkVJ", sort: "hotly", page: 1, limit: 20}) {
		t.Fatalf("first upstream call = %#v", call)
	}
	var stored models.JavReviewCache
	if err := database.Where("jav_id = ? AND sort = ? AND page = ? AND page_size = ?", item.ID, "hotly", 1, 20).Take(&stored).Error; err != nil {
		t.Fatalf("load cache row: %v", err)
	}
	if stored.JavDBMovieID != "7ynkVJ" || stored.PayloadJSON == "" || stored.FetchedAt.IsZero() {
		t.Fatalf("stored cache row = %#v", stored)
	}

	// Second identical request is served from SQLite.
	second := serveJavReviewsRequest(router, base)
	if second.Code != http.StatusOK || second.Body.String() != first.Body.String() {
		t.Fatalf("second status = %d, body = %s", second.Code, second.Body.String())
	}
	if upstream.callCount() != 1 || resolver.callCount() != 1 {
		t.Fatalf("cache hit upstream=%d resolver=%d, want 1/1", upstream.callCount(), resolver.callCount())
	}

	// refresh=1 bypasses the fresh cache and overwrites the row.
	refreshed := serveJavReviewsRequest(router, base+"?refresh=1")
	if refreshed.Code != http.StatusOK {
		t.Fatalf("refresh status = %d, body = %s", refreshed.Code, refreshed.Body.String())
	}
	if upstream.callCount() != 2 || resolver.callCount() != 1 {
		t.Fatalf("refresh upstream=%d resolver=%d, want 2/1", upstream.callCount(), resolver.callCount())
	}
	var rows int64
	if err := database.Model(&models.JavReviewCache{}).Where("jav_id = ?", item.ID).Count(&rows).Error; err != nil || rows != 1 {
		t.Fatalf("cache rows after refresh = %d, err = %v, want 1", rows, err)
	}

	// A different sort uses the stored JavDB movie ID and adds its own row.
	recent := serveJavReviewsRequest(router, base+"?sort=recently")
	if recent.Code != http.StatusOK {
		t.Fatalf("recent status = %d, body = %s", recent.Code, recent.Body.String())
	}
	if upstream.callCount() != 3 || resolver.callCount() != 1 {
		t.Fatalf("recent upstream=%d resolver=%d, want 3/1", upstream.callCount(), resolver.callCount())
	}
	if call := upstream.call(2); call != (stubReviewsCall{movieID: "7ynkVJ", sort: "recently", page: 1, limit: 20}) {
		t.Fatalf("recent upstream call = %#v", call)
	}

	// A different page size is cached separately and computes has_more from it.
	small := serveJavReviewsRequest(router, base+"?limit=1")
	if small.Code != http.StatusOK {
		t.Fatalf("small status = %d, body = %s", small.Code, small.Body.String())
	}
	var smallBody reviews.Page
	if err := json.Unmarshal(small.Body.Bytes(), &smallBody); err != nil {
		t.Fatalf("decode small body: %v", err)
	}
	if len(smallBody.Items) != 1 || !smallBody.HasMore || smallBody.Limit != 1 {
		t.Fatalf("small body = %s", small.Body.String())
	}
	if upstream.callCount() != 4 || resolver.callCount() != 1 {
		t.Fatalf("small upstream=%d resolver=%d, want 4/1", upstream.callCount(), resolver.callCount())
	}
	if call := upstream.call(3); call != (stubReviewsCall{movieID: "7ynkVJ", sort: "hotly", page: 1, limit: 1}) {
		t.Fatalf("small upstream call = %#v", call)
	}
	if err := database.Model(&models.JavReviewCache{}).Where("jav_id = ?", item.ID).Count(&rows).Error; err != nil || rows != 3 {
		t.Fatalf("cache rows = %d, err = %v, want 3", rows, err)
	}

	// The same small page is cached on repeat.
	if again := serveJavReviewsRequest(router, base+"?limit=1"); again.Code != http.StatusOK || again.Body.String() != small.Body.String() {
		t.Fatalf("small cached status = %d, body = %s", again.Code, again.Body.String())
	}
	if upstream.callCount() != 4 {
		t.Fatalf("small cached request called upstream %d times, want 4", upstream.callCount())
	}
}
