package rescrape

import (
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbpkg "javboss/internal/db"
	"javboss/internal/jav/scrape"
	"javboss/internal/util"
	"javboss/internal/models"
)

func writeCover(t *testing.T, dir, code, ext string, width, height int) {
	t.Helper()
	var img image.Image = image.NewRGBA(image.Rect(0, 0, width, height))
	path := filepath.Join(dir, strings.ToLower(code)+ext)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if ext == ".png" {
		_ = png.Encode(f, img)
		return
	}
	// Pad JPEG with enough distinct pixels so it clears the 5KB validity floor.
	big := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			big.Set(x, y, color.RGBA{R: uint8(x % 251), G: uint8(y % 251), B: uint8((x * y) % 251), A: 255})
		}
	}
	_ = jpeg.Encode(f, big, nil)
	_ = img
}

func TestIsIncomplete(t *testing.T) {
	studio := int64(1)
	series := int64(2)
	// 演员与标签也参与推荐打分，因此它们缺失同样视为不完整。
	complete := models.Jav{
		ReleaseUnix: 1, DurationMin: 1, StudioID: &studio, SeriesID: &series,
		IdolCount: 2, TagCount: 3,
	}
	if IsIncomplete(&complete) {
		t.Fatal("complete record reported incomplete")
	}
	if !IsIncomplete(&models.Jav{
		ReleaseUnix: 1, DurationMin: 1, StudioID: &studio, IdolCount: 1, TagCount: 1,
	}) {
		t.Fatal("missing series must be incomplete")
	}
	if !IsIncomplete(&models.Jav{
		ReleaseUnix: 1, DurationMin: 1, StudioID: &studio, SeriesID: &series,
		IdolCount: 0, TagCount: 3,
	}) {
		t.Fatal("missing idols must be incomplete")
	}
	if !IsIncomplete(&models.Jav{
		ReleaseUnix: 1, DurationMin: 1, StudioID: &studio, SeriesID: &series,
		IdolCount: 2, TagCount: 0,
	}) {
		t.Fatal("missing tags must be incomplete")
	}
}

func TestIsLowResCover(t *testing.T) {
	dir := t.TempDir()
	writeCover(t, dir, "SMALL-001", ".jpg", 320, 450)
	if !IsLowResCover(dir, "SMALL-001") {
		t.Fatal("320px cover must be treated as low-res thumbnail")
	}
	writeCover(t, dir, "BIG-001", ".png", 800, 1200)
	if IsLowResCover(dir, "BIG-001") {
		t.Fatal("800px cover must be treated as full-size")
	}
	if !IsLowResCover(dir, "MISSING-001") {
		t.Fatal("missing cover must be treated as needing download")
	}
}

func TestRunFillsMissingFieldsOnlyAndReplacesLowResCover(t *testing.T) {
	database, err := dbpkg.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, dbErr := database.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	store := dbpkg.NewStore(database)
	coverDir := t.TempDir()
	item := models.Jav{
		Code: "OLD-001", Title: "User edited title", ZhTitle: "用户中文", Rating: 4.5,
		ReleaseUnix: 0, DurationMin: 0, StudioID: nil, SeriesID: nil,
	}
	if _, err := store.SaveJavInfo(context.Background(), &scrape.JavInfo{
		Code: item.Code, Title: item.Title, Provider: scrape.ProviderJavDBAPI,
	}); err != nil {
		t.Fatal(err)
	}
	// Configure the partial state explicitly after the minimal save.
	if err := database.Model(&models.Jav{}).Where("code = ?", item.Code).Updates(map[string]any{
		"release_unix": 0, "duration_min": 0, "studio_id": nil, "series_id": nil,
		"zh_title": item.ZhTitle, "rating": item.Rating,
	}).Error; err != nil {
		t.Fatal(err)
	}
	writeCover(t, coverDir, item.Code, ".jpg", 320, 450)

	downloaded := ""
	stats, err := Run(context.Background(), Dependencies{
		Store:    store,
		CoverDir: coverDir,
		// 上游把候选参数改成 util.JavCodeCandidates 结构体
		ResolveInfo: func(_ context.Context, candidates util.JavCodeCandidates) (*scrape.JavInfo, error) {
			codes := candidates.All()
			if len(codes) != 1 || codes[0] != "OLD-001" {
				t.Fatalf("codes = %v", codes)
			}
			return &scrape.JavInfo{
				Code: "OLD-001", Title: "Provider title", ReleaseUnix: 1700000000, DurationMin: 120,
				Studio: "Provider studio", Series: "Provider series",
				CoverURL: "https://example.com/full.jpg", Provider: scrape.ProviderJavBus,
			}, nil
		},
		Download: func(_ context.Context, _, code, url string) error {
			downloaded = code + "|" + url
			return nil
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stats.MetadataFixed != 1 || stats.CoversFixed != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	var got models.Jav
	if err := database.Preload("Studio").Preload("Series").Where("code = ?", item.Code).First(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.ReleaseUnix != 1700000000 || got.DurationMin != 120 {
		t.Errorf("filled release/duration = %d/%d", got.ReleaseUnix, got.DurationMin)
	}
	if got.Series == nil || got.Series.Name != "Provider series" {
		t.Errorf("series = %+v", got.Series)
	}
	if got.Title != "User edited title" || got.ZhTitle != "用户中文" || got.Rating != 4.5 {
		t.Errorf("user fields changed: title=%q zh=%q rating=%v", got.Title, got.ZhTitle, got.Rating)
	}
	if downloaded != "OLD-001|https://example.com/full.jpg" {
		t.Errorf("download = %q", downloaded)
	}
}
