package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	dbpkg "javboss/internal/db"
	"javboss/internal/jav/scrape"
	"javboss/internal/models"
	"javboss/internal/util"

	"github.com/gin-gonic/gin"
)

func TestCreateJavEditOptionsReturnsPersistentIDs(t *testing.T) {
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
	router.POST("/jav/idols", createJavIdol)
	router.POST("/jav/tags/scraped", createJavScrapedTag)
	router.GET("/jav/tags", listJavTags)
	requestJSON := func(method, path, body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		return recorder
	}

	idolResponse := requestJSON(http.MethodPost, "/jav/idols", `{"name":"即時建立女优"}`)
	if idolResponse.Code != http.StatusCreated {
		t.Fatalf("create idol status = %d body=%s", idolResponse.Code, idolResponse.Body.String())
	}
	var idol dbpkg.JavIdolSummary
	if err := json.Unmarshal(idolResponse.Body.Bytes(), &idol); err != nil {
		t.Fatalf("decode idol response: %v", err)
	}
	if idol.ID <= 0 || idol.Name != "即時建立女优" {
		t.Fatalf("created idol = %#v", idol)
	}

	duplicateResponse := requestJSON(http.MethodPost, "/jav/idols", `{"name":"即時建立女优"}`)
	var duplicate dbpkg.JavIdolSummary
	if err := json.Unmarshal(duplicateResponse.Body.Bytes(), &duplicate); err != nil {
		t.Fatalf("decode duplicate idol response: %v", err)
	}
	if duplicateResponse.Code != http.StatusCreated || duplicate.ID != idol.ID {
		t.Fatalf("duplicate idol = %#v status=%d, want id %d", duplicate, duplicateResponse.Code, idol.ID)
	}

	tagResponse := requestJSON(http.MethodPost, "/jav/tags/scraped", `{"name":"无码"}`)
	if tagResponse.Code != http.StatusCreated {
		t.Fatalf("create scraped tag status = %d body=%s", tagResponse.Code, tagResponse.Body.String())
	}
	var tag dbpkg.JavTagCount
	if err := json.Unmarshal(tagResponse.Body.Bytes(), &tag); err != nil {
		t.Fatalf("decode scraped tag response: %v", err)
	}
	if tag.ID <= 0 || tag.Name != "無碼" || tag.Provider != int(scrape.ProviderManualScrape) {
		t.Fatalf("created scraped tag = %#v", tag)
	}

	listResponse := requestJSON(http.MethodGet, "/jav/tags", "")
	if listResponse.Code != http.StatusOK {
		t.Fatalf("list tags status = %d body=%s", listResponse.Code, listResponse.Body.String())
	}
	var tags []dbpkg.JavTagCount
	if err := json.Unmarshal(listResponse.Body.Bytes(), &tags); err != nil {
		t.Fatalf("decode tags response: %v", err)
	}
	if len(tags) != 1 || tags[0].ID != tag.ID || tags[0].Count != 0 {
		t.Fatalf("listed tags = %#v, want zero-count created tag %#v", tags, tag)
	}
}

func acceptJavSampleImageURL(_ context.Context, _ string) (bool, error) {
	return true, nil
}

func TestLookupJavSampleImagesByProviderFallsBackFromJavMenuToJavBus(t *testing.T) {
	var calls []scrape.Provider
	images, err := lookupJavSampleImagesByProvider(context.Background(), &models.Jav{Code: "IPX-228"}, false, func(_ context.Context, code string, provider scrape.Provider) (*scrape.JavInfo, error) {
		if code != "IPX-228" {
			t.Fatalf("unexpected code: %q", code)
		}
		calls = append(calls, provider)
		switch provider {
		case scrape.ProviderJavMenu:
			return &scrape.JavInfo{Code: code, Provider: provider}, nil
		case scrape.ProviderJavBus:
			return &scrape.JavInfo{
				Code:     code,
				Provider: provider,
				SampleImages: []scrape.SampleImage{
					{
						ThumbnailURL: "https://example.com/thumb.jpg",
						DetailURL:    "https://example.com/detail.jpg",
					},
				},
			}, nil
		default:
			t.Fatalf("unexpected provider: %s", provider.String())
			return nil, nil
		}
	}, acceptJavSampleImageURL)
	if err != nil {
		t.Fatalf("lookup sample images: %v", err)
	}
	if !reflect.DeepEqual(calls, []scrape.Provider{scrape.ProviderJavMenu, scrape.ProviderJavBus}) {
		t.Fatalf("provider calls = %#v", calls)
	}
	want := models.JavSampleImages{
		{
			ThumbnailURL: "https://example.com/thumb.jpg",
			DetailURL:    "https://example.com/detail.jpg",
		},
	}
	if !reflect.DeepEqual(images, want) {
		t.Fatalf("sample images = %#v, want %#v", images, want)
	}
}

func TestLookupJavSampleImagesByProviderStopsAfterJavMenuSuccess(t *testing.T) {
	var calls []scrape.Provider
	images, err := lookupJavSampleImagesByProvider(context.Background(), &models.Jav{Code: "IPX-228"}, false, func(_ context.Context, _ string, provider scrape.Provider) (*scrape.JavInfo, error) {
		calls = append(calls, provider)
		if provider != scrape.ProviderJavMenu {
			return nil, errors.New("JavBus must not be called after JavMenu succeeds")
		}
		return &scrape.JavInfo{
			SampleImages: []scrape.SampleImage{
				{ThumbnailURL: "thumbnail", DetailURL: "detail"},
			},
		}, nil
	}, acceptJavSampleImageURL)
	if err != nil {
		t.Fatalf("lookup sample images: %v", err)
	}
	if len(images) != 1 {
		t.Fatalf("sample image count = %d, want 1", len(images))
	}
	if !reflect.DeepEqual(calls, []scrape.Provider{scrape.ProviderJavMenu}) {
		t.Fatalf("provider calls = %#v", calls)
	}
}

func TestRefreshJavSampleImagesSkipsCurrentList(t *testing.T) {
	const oldURL = "https://example.org/old.jpg"
	const newURL = "https://example.org/new.jpg"
	item := &models.Jav{Code: "IPX-228", SampleImages: models.JavSampleImages{{ThumbnailURL: oldURL, DetailURL: oldURL}}}
	for _, alternate := range []scrape.Provider{scrape.ProviderJavMenu, scrape.ProviderJavBus, scrape.ProviderUnknown} {
		t.Run(alternate.String(), func(t *testing.T) {
			lookup := func(_ context.Context, _ string, provider scrape.Provider) (*scrape.JavInfo, error) {
				url := oldURL
				if provider == alternate {
					url = newURL
				}
				return &scrape.JavInfo{SampleImages: []scrape.SampleImage{{DetailURL: url}}}, nil
			}
			images, err := lookupJavSampleImagesByProvider(t.Context(), item, true, lookup, acceptJavSampleImageURL)
			if err != nil {
				t.Fatal(err)
			}
			if alternate == scrape.ProviderUnknown {
				if len(images) != 0 {
					t.Fatalf("returned current images: %v", images)
				}
			} else if len(images) != 1 || images[0].DetailURL != newURL {
				t.Fatalf("expected alternate images, got %v", images)
			}
		})
	}
}

func TestLookupFC2SampleImagesUsesOnlyFreeJavBT(t *testing.T) {
	timeout := errors.New("timeout")
	for _, tc := range []struct {
		name, code         string
		lookupErr, wantErr error
		empty, invalid     bool
		wantImages         int
	}{
		{name: "standard", code: " fc2-ppv-0012345 ", wantImages: 1},
		{name: "compact", code: "FC2PPV0012345", wantImages: 1},
		{name: "underscores", code: "FC2_PPV_0012345", wantImages: 1},
		{name: "not found", code: "FC2-PPV-0012345", lookupErr: scrape.ErrNotFound},
		{name: "failed", code: "FC2-PPV-0012345", lookupErr: timeout, wantErr: timeout},
		{name: "empty", code: "FC2-PPV-0012345", empty: true},
		{name: "invalid image", code: "FC2-PPV-0012345", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []scrape.Provider
			images, err := lookupJavSampleImagesByProvider(t.Context(), &models.Jav{Code: tc.code}, false, func(_ context.Context, code string, provider scrape.Provider) (*scrape.JavInfo, error) {
				calls = append(calls, provider)
				if code != "FC2-PPV-0012345" {
					t.Fatalf("unexpected lookup: %s %q", provider, code)
				}
				if tc.lookupErr != nil {
					return nil, tc.lookupErr
				}
				if tc.empty {
					return &scrape.JavInfo{}, nil
				}
				return &scrape.JavInfo{SampleImages: []scrape.SampleImage{{DetailURL: "sample.jpg"}}}, nil
			}, func(context.Context, string) (bool, error) {
				return !tc.invalid, nil
			})
			wantCalls := []scrape.Provider{scrape.ProviderFreeJavBT}
			if !reflect.DeepEqual(calls, wantCalls) || !errors.Is(err, tc.wantErr) || len(images) != tc.wantImages {
				t.Fatalf("calls = %v, images = %v, err = %v", calls, images, err)
			}
		})
	}
}

func TestLookupJavSampleImagesByProviderPreservesTemporaryErrors(t *testing.T) {
	temporaryErr := errors.New("network timeout")
	images, err := lookupJavSampleImagesByProvider(context.Background(), &models.Jav{Code: "IPX-228"}, false, func(_ context.Context, _ string, provider scrape.Provider) (*scrape.JavInfo, error) {
		switch provider {
		case scrape.ProviderJavMenu:
			return nil, temporaryErr
		case scrape.ProviderJavBus:
			return nil, scrape.ErrNotFound
		case scrape.ProviderAvmoo:
			return nil, scrape.ErrNotFound
		default:
			t.Fatalf("unexpected provider: %s", provider.String())
			return nil, nil
		}
	}, acceptJavSampleImageURL)
	if len(images) != 0 {
		t.Fatalf("sample image count = %d, want 0", len(images))
	}
	if !errors.Is(err, temporaryErr) {
		t.Fatalf("lookup error = %v, want network timeout", err)
	}
}

func TestLookupJavSampleImagesByProviderTreatsConfirmedMissAsNotFound(t *testing.T) {
	images, err := lookupJavSampleImagesByProvider(context.Background(), &models.Jav{Code: "IPX-228"}, false, func(_ context.Context, _ string, _ scrape.Provider) (*scrape.JavInfo, error) {
		return nil, scrape.ErrNotFound
	}, acceptJavSampleImageURL)
	if err != nil {
		t.Fatalf("confirmed miss returned error: %v", err)
	}
	if len(images) != 0 {
		t.Fatalf("sample image count = %d, want 0", len(images))
	}
}

func TestLookupJavSampleImagesByProviderValidatesLastDetailURLAndFallsBack(t *testing.T) {
	var calls []scrape.Provider
	var validated []string
	images, err := lookupJavSampleImagesByProvider(
		context.Background(),
		&models.Jav{Code: "IPX-228"},
		false,
		func(_ context.Context, _ string, provider scrape.Provider) (*scrape.JavInfo, error) {
			calls = append(calls, provider)
			return &scrape.JavInfo{SampleImages: []scrape.SampleImage{
				{ThumbnailURL: "thumb-1", DetailURL: provider.String() + "-detail-1"},
				{ThumbnailURL: "thumb-2", DetailURL: provider.String() + "-detail-10"},
			}}, nil
		},
		func(_ context.Context, detailURL string) (bool, error) {
			validated = append(validated, detailURL)
			return strings.HasPrefix(detailURL, "javbus-"), nil
		},
	)
	if err != nil {
		t.Fatalf("lookup sample images: %v", err)
	}
	if !reflect.DeepEqual(calls, []scrape.Provider{scrape.ProviderJavMenu, scrape.ProviderJavBus}) {
		t.Fatalf("provider calls = %#v", calls)
	}
	if !reflect.DeepEqual(validated, []string{"javmenu-detail-10", "javbus-detail-10"}) {
		t.Fatalf("validated URLs = %#v", validated)
	}
	if len(images) != 2 || images[1].DetailURL != "javbus-detail-10" {
		t.Fatalf("sample images = %#v", images)
	}
}

func TestValidateJavSampleImageDetailURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/valid.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00})
		case "/invalid.jpg":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("not an image"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	tests := []struct {
		name string
		url  string
		want bool
	}{
		{name: "valid image", url: server.URL + "/valid.jpg", want: true},
		{name: "HTML response", url: server.URL + "/invalid.jpg", want: false},
		{name: "missing image", url: server.URL + "/missing.jpg", want: false},
		{name: "invalid URL", url: "javascript:alert(1)", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := validateJavSampleImageDetailURL(context.Background(), test.url)
			if err != nil {
				t.Fatalf("validate detail URL: %v", err)
			}
			if got != test.want {
				t.Fatalf("valid = %v, want %v", got, test.want)
			}
		})
	}
}

func TestListSimilarJavs(t *testing.T) {
	deps := newTestDependencies()
	database, err := dbpkg.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}

	deps.database = database
	deps.bindDatabase(t)
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	idol := models.JavIdol{Name: "Similar idol"}
	if err := database.Create(&idol).Error; err != nil {
		t.Fatal(err)
	}
	source := models.Jav{Code: "SIM-000", Title: "Source"}
	if err := database.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.Create(&models.JavIdolMap{JavID: source.ID, JavIdolID: idol.ID}).Error; err != nil {
		t.Fatal(err)
	}
	candidates := make([]models.Jav, 0, 6)
	for index, rating := range []float64{4.5, 4.4, 4.3, 4.2, 4.1, 4.0} {
		item := models.Jav{Code: fmt.Sprintf("SIM-%03d", index+1), Title: "Similar", Rating: rating}
		if err := database.Create(&item).Error; err != nil {
			t.Fatal(err)
		}
		if err := database.Create(&models.JavIdolMap{JavID: item.ID, JavIdolID: idol.ID}).Error; err != nil {
			t.Fatal(err)
		}
		candidates = append(candidates, item)
	}

	router := gin.New()
	router.GET("/jav/items/:id/similar", listSimilarJavs)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/jav/items/%d/similar?limit=10", source.ID), nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var payload struct {
		Items []struct {
			ID     int64   `json:"id"`
			Code   string  `json:"code"`
			Rating float64 `json:"rating"`
		} `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 5 {
		t.Fatalf("item count = %d, want 5: %s", len(payload.Items), response.Body.String())
	}
	for index, item := range payload.Items {
		if item.ID == source.ID {
			t.Fatalf("source item should not be recommended: %+v", item)
		}
		if index > 0 && item.Rating > payload.Items[index-1].Rating {
			t.Fatalf("ratings not sorted descending: %+v", payload.Items)
		}
	}
	if payload.Items[0].ID != candidates[0].ID || payload.Items[0].Rating != 4.5 {
		t.Fatalf("unexpected first recommendation: %+v", payload.Items[0])
	}

	for _, tc := range []struct {
		id     string
		status int
	}{
		{"999", http.StatusNotFound},
		{"invalid", http.StatusBadRequest},
		{"0", http.StatusBadRequest},
	} {
		t.Run(tc.id, func(t *testing.T) {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/jav/items/"+tc.id+"/similar", nil))
			if response.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, tc.status, response.Body.String())
			}
		})
	}
}

func TestResolveJavByCodeUsesScrapedMetadataAndCover(t *testing.T) {
	deps := newTestDependencies()
	database, err := dbpkg.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	deps.database = database
	deps.bindDatabase(t)
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	enrichDone := make(chan struct{})
	downloadedURL := ""
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/jav/by-code", func(c *gin.Context) {
		resolveJavByCodeWithDeps(c, javResolveDependencies{
			// 上游把候选参数合成 util.JavCodeCandidates
			resolveInfo: func(_ context.Context, candidates util.JavCodeCandidates) (*scrape.JavInfo, error) {
				codes := candidates.All()
				uncensored := candidates.Uncensored
				if len(codes) != 1 || codes[0] != "MUDR-032" || len(uncensored) != 1 || uncensored[0] != "MUDR-032" {
					t.Fatalf("resolve codes = %v, uncensored = %v", codes, uncensored)
				}
				return &scrape.JavInfo{
					Code:        "MUDR-032",
					Title:       "Scraped title",
					ReleaseUnix: 1700000000,
					DurationMin: 145,
					Studio:      "Scraped studio",
					Series:      "Scraped series",
					CoverURL:    "https://example.com/hd-cover.jpg",
					Provider:    scrape.ProviderJavBus,
				}, nil
			},
			downloadCover: func(_ context.Context, _ string, url string) { downloadedURL = url },
			onEnrichDone:  func() { close(enrichDone) },
		})
	})

	body := `{"code":"MUDR-032","title":"Rec title","zh_title":"推荐中文标题","rating":4.5,"cover_url":"https://cdn.example.com/thumb-t.jpg"}`
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/jav/by-code", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}

	// The POST must return immediately with a minimal record; the Chinese
	// recommendation title is stored as zh_title so the modal is readable.
	var immediate models.Jav
	if err := database.Where("code = ?", "MUDR-032").First(&immediate).Error; err != nil {
		t.Fatal(err)
	}
	if immediate.ZhTitle != "推荐中文标题" {
		t.Errorf("immediate zh_title = %q, want recommendation title", immediate.ZhTitle)
	}
	select {
	case <-enrichDone:
	case <-time.After(5 * time.Second):
		t.Fatal("background enrichment did not finish")
	}

	var jav models.Jav
	if err := database.Preload("Studio").Preload("Series").Where("code = ?", "MUDR-032").First(&jav).Error; err != nil {
		t.Fatal(err)
	}
	if jav.ReleaseUnix != 1700000000 {
		t.Errorf("release_unix = %d, want 1700000000", jav.ReleaseUnix)
	}
	if jav.DurationMin != 145 {
		t.Errorf("duration_min = %d, want 145", jav.DurationMin)
	}
	if jav.Studio == nil || jav.Studio.Name != "Scraped studio" {
		t.Errorf("studio = %+v, want Scraped studio", jav.Studio)
	}
	if jav.Series == nil || jav.Series.Name != "Scraped series" {
		t.Errorf("series = %+v, want Scraped series", jav.Series)
	}
	if jav.ZhTitle != "推荐中文标题" {
		t.Errorf("zh_title = %q, want recommendation value", jav.ZhTitle)
	}
	if jav.Rating != 4.5 {
		t.Errorf("rating = %v, want recommendation rating 4.5", jav.Rating)
	}
	if downloadedURL != "https://example.com/hd-cover.jpg" {
		t.Errorf("downloaded cover = %q, want scraped high-res URL (not the recommendation thumbnail)", downloadedURL)
	}
}

func TestResolveJavByCodeReturnsBeforeScrapeFinishes(t *testing.T) {
	deps := newTestDependencies()
	database, err := dbpkg.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	deps.database = database
	deps.bindDatabase(t)
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	scrapeStarted := make(chan struct{})
	releaseScrape := make(chan struct{})
	enrichDone := make(chan struct{})
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/jav/by-code", func(c *gin.Context) {
		resolveJavByCodeWithDeps(c, javResolveDependencies{
			resolveInfo: func(context.Context, util.JavCodeCandidates) (*scrape.JavInfo, error) {
				close(scrapeStarted)
				<-releaseScrape
				return &scrape.JavInfo{Code: "FAST-001", Title: "Scraped", ReleaseUnix: 1700000000}, nil
			},
			downloadCover: func(context.Context, string, string) {},
			onEnrichDone:  func() { close(enrichDone) },
		})
	})

	body := `{"code":"FAST-001","title":"中文标题","cover_url":"https://cdn.example.com/thumb-t.jpg"}`
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/jav/by-code", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() {
		router.ServeHTTP(response, request)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("POST waited for the background scrape")
	}
	select {
	case <-scrapeStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("background scrape never started")
	}
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var immediate models.Jav
	if err := database.Where("code = ?", "FAST-001").First(&immediate).Error; err != nil {
		t.Fatal(err)
	}
	if immediate.ZhTitle != "中文标题" {
		t.Errorf("immediate zh_title = %q, want 中文标题", immediate.ZhTitle)
	}
	close(releaseScrape)
	select {
	case <-enrichDone:
	case <-time.After(5 * time.Second):
		t.Fatal("background enrichment did not finish")
	}
}

func TestResolveJavByCodeFallsBackWhenScrapeFails(t *testing.T) {
	deps := newTestDependencies()
	database, err := dbpkg.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	deps.database = database
	deps.bindDatabase(t)
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	enrichDone := make(chan struct{})
	downloadedURL := ""
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/jav/by-code", func(c *gin.Context) {
		resolveJavByCodeWithDeps(c, javResolveDependencies{
			resolveInfo:   func(context.Context, util.JavCodeCandidates) (*scrape.JavInfo, error) { return nil, scrape.ErrNotFound },
			downloadCover: func(_ context.Context, _ string, url string) { downloadedURL = url },
			onEnrichDone:  func() { close(enrichDone) },
		})
	})

	body := `{"code":"ABCD-123","title":"Fallback title","rating":3.5,"cover_url":"https://cdn.example.com/thumb-t.jpg"}`
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/jav/by-code", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	select {
	case <-enrichDone:
	case <-time.After(5 * time.Second):
		t.Fatal("background enrichment did not finish")
	}

	var jav models.Jav
	if err := database.Where("code = ?", "ABCD-123").First(&jav).Error; err != nil {
		t.Fatal(err)
	}
	if jav.ZhTitle != "Fallback title" || jav.Rating != 3.5 {
		t.Errorf("fallback record = %+v", jav)
	}
	if downloadedURL != "https://cdn.example.com/thumb-t.jpg" {
		t.Errorf("fallback cover = %q, want recommendation thumbnail URL", downloadedURL)
	}
}

func TestResolveJavByCodeBackfillsExistingIncompleteRecord(t *testing.T) {
	deps := newTestDependencies()
	database, err := dbpkg.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	deps.database = database
	deps.bindDatabase(t)
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	incomplete := models.Jav{Code: "MUDR-032", Title: "Old partial title", Rating: 4.0}
	if err := database.Create(&incomplete).Error; err != nil {
		t.Fatal(err)
	}
	enrichDone := make(chan struct{})
	resolveCalls := 0
	downloadedURL := ""
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/jav/by-code", func(c *gin.Context) {
		resolveJavByCodeWithDeps(c, javResolveDependencies{
			resolveInfo: func(_ context.Context, candidates util.JavCodeCandidates) (*scrape.JavInfo, error) {
				resolveCalls++
				codes := candidates.All()
				if len(codes) != 1 || codes[0] != "MUDR-032" {
					t.Fatalf("resolve codes = %v", codes)
				}
				return &scrape.JavInfo{
					Code: "MUDR-032", Title: "Scraped title", ReleaseUnix: 1700000000, DurationMin: 145,
					Studio: "Scraped studio", Series: "Scraped series",
					CoverURL: "https://example.com/hd-cover.jpg", Provider: scrape.ProviderJavBus,
				}, nil
			},
			downloadCover: func(_ context.Context, _ string, url string) { downloadedURL = url },
			onEnrichDone:  func() { close(enrichDone) },
		})
	})

	body := `{"code":"MUDR-032","title":"Rec title","cover_url":"https://cdn.example.com/thumb-t.jpg"}`
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/jav/by-code", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var result struct {
		ID      int64 `json:"id"`
		Created bool  `json:"created"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.ID != incomplete.ID || result.Created {
		t.Fatalf("result = %+v, want existing id %d created=false", result, incomplete.ID)
	}
	select {
	case <-enrichDone:
	case <-time.After(5 * time.Second):
		t.Fatal("background backfill did not finish")
	}
	if resolveCalls != 1 {
		t.Errorf("resolve calls = %d, want 1", resolveCalls)
	}

	var jav models.Jav
	if err := database.Preload("Studio").Preload("Series").First(&jav, incomplete.ID).Error; err != nil {
		t.Fatal(err)
	}
	if jav.ReleaseUnix != 1700000000 || jav.DurationMin != 145 {
		t.Errorf("backfilled release/duration = %d/%d", jav.ReleaseUnix, jav.DurationMin)
	}
	if jav.Studio == nil || jav.Series == nil {
		t.Errorf("backfilled studio/series missing: studio=%+v series=%+v", jav.Studio, jav.Series)
	}
	if downloadedURL != "https://example.com/hd-cover.jpg" {
		t.Errorf("downloaded cover = %q, want high-res URL", downloadedURL)
	}
}

func TestResolveJavByCodeDoesNotRescrapeCompleteRecord(t *testing.T) {
	deps := newTestDependencies()
	database, err := dbpkg.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	deps.database = database
	deps.bindDatabase(t)
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	complete := models.Jav{Code: "COMP-001", Title: "Complete title", ReleaseUnix: 1600000000, DurationMin: 120}
	if err := database.Create(&complete).Error; err != nil {
		t.Fatal(err)
	}
	resolveCalls := 0
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/jav/by-code", func(c *gin.Context) {
		resolveJavByCodeWithDeps(c, javResolveDependencies{
			resolveInfo: func(context.Context, util.JavCodeCandidates) (*scrape.JavInfo, error) {
				resolveCalls++
				return &scrape.JavInfo{Code: "COMP-001", Provider: scrape.ProviderJavBus}, nil
			},
			downloadCover: func(context.Context, string, string) {},
		})
	})

	body := `{"code":"COMP-001","title":"Rec title","cover_url":"https://cdn.example.com/thumb-t.jpg"}`
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/jav/by-code", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if resolveCalls != 0 {
		t.Errorf("resolve calls = %d, want 0 for a complete record", resolveCalls)
	}
}

func TestGetJavItemDetail(t *testing.T) {
	deps := newTestDependencies()
	database, err := dbpkg.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}

	deps.database = database
	deps.bindDatabase(t)
	t.Cleanup(func() {

		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	studio := models.JavStudio{ID: 2, Name: "Detail studio"}
	if err := database.Create(&studio).Error; err != nil {
		t.Fatal(err)
	}
	item := models.Jav{ID: 1, Code: "ABC-001", Title: "Detail title", StudioID: &studio.ID}
	if err := database.Create(&item).Error; err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.GET("/jav/items/:id", getJavItem)
	for _, tc := range []struct {
		id     string
		status int
	}{
		{"1", http.StatusOK}, {"99", http.StatusNotFound}, {"invalid", http.StatusBadRequest}, {"0", http.StatusBadRequest}, {"-1", http.StatusBadRequest},
	} {
		t.Run(tc.id, func(t *testing.T) {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/jav/items/"+tc.id, nil))
			if response.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, tc.status, response.Body.String())
			}
			if tc.status == http.StatusOK {
				var loaded models.Jav
				if err := json.Unmarshal(response.Body.Bytes(), &loaded); err != nil {
					t.Fatal(err)
				}
				if loaded.ID != item.ID || loaded.Code != item.Code || loaded.Title != item.Title || loaded.Studio == nil || loaded.Studio.Name != studio.Name {
					t.Fatalf("unexpected detail: %+v", loaded)
				}
			}
		})
	}
}
