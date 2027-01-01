package db

import (
	"context"
	"testing"
	"time"

	"javboss/internal/models"
)

func TestJavReviewCacheStore(t *testing.T) {
	deps := newTestDependencies()
	openTestDB(deps, t)
	store := deps.store
	ctx := context.Background()

	missing, err := store.GetJavReviewCache(ctx, 310, "hotly", 1, 20)
	if err != nil || missing != nil {
		t.Fatalf("missing entry = %#v, err = %v", missing, err)
	}
	if movieID, err := store.JavReviewMovieID(ctx, 310); err != nil || movieID != "" {
		t.Fatalf("missing movie id = %q, err = %v", movieID, err)
	}
	if err := store.SaveJavReviewCache(ctx, nil); err == nil {
		t.Fatalf("SaveJavReviewCache(nil) succeeded, want error")
	}

	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	first := &models.JavReviewCache{
		JavID: 310, Sort: "hotly", Page: 1, PageSize: 20,
		JavDBMovieID: "7ynkVJ",
		PayloadJSON:  `{"items":[{"id":1}],"has_more":true}`,
		FetchedAt:    base,
	}
	if err := store.SaveJavReviewCache(ctx, first); err != nil {
		t.Fatalf("save first entry: %v", err)
	}
	loaded, err := store.GetJavReviewCache(ctx, 310, "hotly", 1, 20)
	if err != nil || loaded == nil {
		t.Fatalf("load first entry = %#v, err = %v", loaded, err)
	}
	if loaded.JavID != 310 || loaded.Sort != "hotly" || loaded.Page != 1 || loaded.PageSize != 20 ||
		loaded.JavDBMovieID != "7ynkVJ" || loaded.PayloadJSON != first.PayloadJSON || !loaded.FetchedAt.Equal(base) {
		t.Fatalf("loaded entry = %#v", loaded)
	}

	// Sort, page and page size are all part of the cache key.
	for _, key := range []struct {
		sort           string
		page, pageSize int
	}{
		{sort: "recently", page: 1, pageSize: 20},
		{sort: "hotly", page: 2, pageSize: 20},
		{sort: "hotly", page: 1, pageSize: 10},
	} {
		other, err := store.GetJavReviewCache(ctx, 310, key.sort, key.page, key.pageSize)
		if err != nil || other != nil {
			t.Fatalf("unexpected entry for %+v: %#v err=%v", key, other, err)
		}
	}

	second := &models.JavReviewCache{
		JavID: 310, Sort: "recently", Page: 2, PageSize: 5,
		JavDBMovieID: "otherId", PayloadJSON: `{"items":[],"has_more":false}`,
		FetchedAt: base.Add(time.Hour),
	}
	if err := store.SaveJavReviewCache(ctx, second); err != nil {
		t.Fatalf("save second entry: %v", err)
	}
	if movieID, err := store.JavReviewMovieID(ctx, 310); err != nil || movieID != "otherId" {
		t.Fatalf("latest movie id = %q, err = %v, want otherId", movieID, err)
	}

	// Saving the same key replaces the stored page without adding a row.
	updated := &models.JavReviewCache{
		JavID: 310, Sort: "hotly", Page: 1, PageSize: 20,
		JavDBMovieID: "7ynkVJ", PayloadJSON: `{"items":[],"has_more":false}`,
		FetchedAt: base.Add(2 * time.Hour),
	}
	if err := store.SaveJavReviewCache(ctx, updated); err != nil {
		t.Fatalf("update first entry: %v", err)
	}
	loaded, err = store.GetJavReviewCache(ctx, 310, "hotly", 1, 20)
	if err != nil || loaded == nil || loaded.PayloadJSON != updated.PayloadJSON || !loaded.FetchedAt.Equal(updated.FetchedAt) {
		t.Fatalf("updated entry = %#v, err = %v", loaded, err)
	}
	var count int64
	if err := deps.database.Model(&models.JavReviewCache{}).Where("jav_id = ?", 310).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("jav_review_cache rows = %d, err = %v, want 2", count, err)
	}
	if movieID, err := store.JavReviewMovieID(ctx, 310); err != nil || movieID != "7ynkVJ" {
		t.Fatalf("latest movie id after update = %q, err = %v, want 7ynkVJ", movieID, err)
	}

	empty := &models.JavReviewCache{
		JavID: 311, Sort: "hotly", Page: 1, PageSize: 20,
		JavDBMovieID: "", PayloadJSON: `{"items":[],"has_more":false}`,
		FetchedAt: base,
	}
	if err := store.SaveJavReviewCache(ctx, empty); err != nil {
		t.Fatalf("save entry without movie id: %v", err)
	}
	if movieID, err := store.JavReviewMovieID(ctx, 311); err != nil || movieID != "" {
		t.Fatalf("movie id for empty mapping = %q, err = %v", movieID, err)
	}
}
