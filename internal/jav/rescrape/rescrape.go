// Package rescrape implements the one-off maintenance job that fills missing
// JAV metadata and refreshes low-resolution covers for existing records.
package rescrape

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"strings"
	"time"

	"javboss/internal/common/logging"
	dbpkg "javboss/internal/db"
	"javboss/internal/jav/scrape"
	"javboss/internal/jav/scrape/cover"
	"javboss/internal/models"
	"javboss/internal/util"
)

const lowResCoverWidth = 480

type Dependencies struct {
	Store       *dbpkg.Store
	CoverDir    string
	ResolveInfo func(context.Context, util.JavCodeCandidates) (*scrape.JavInfo, error)
	Download    func(context.Context, string, string, string) error
}

type Stats struct {
	Scanned       int
	AlreadyGood   int
	ScrapeFailed  int
	MetadataFixed int
	CoversFixed   int
	Errors        int
}

// IsIncomplete reports scrape-only fields that are still missing.
func IsIncomplete(item *models.Jav) bool {
	if item.ReleaseUnix <= 0 || item.DurationMin <= 0 ||
		item.StudioID == nil || item.SeriesID == nil {
		return true
	}
	// 演员和标签也参与推荐打分（同演员 3 分、同标签按稀有度加权），
	// 缺这两项的作品即便其它字段齐全也应补一次，否则永远进不了推荐候选。
	return item.IdolCount == 0 || item.TagCount == 0
}

// IsLowResCover reports whether the existing cover is a small thumbnail that
// should be replaced with the provider's full-size image.
func IsLowResCover(coverDir, code string) bool {
	path, ok := cover.FindPath(coverDir, code)
	if !ok {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	img, _, err := image.DecodeConfig(f)
	if err != nil {
		return true
	}
	return img.Width < lowResCoverWidth
}

// NeedsRescrape combines metadata and cover checks.
func NeedsRescrape(item *models.Jav, coverDir string) bool {
	if item == nil || strings.TrimSpace(item.Code) == "" {
		return false
	}
	return IsIncomplete(item) || IsLowResCover(coverDir, item.Code)
}

// Run scrapes every JAV that needs it. Only missing metadata fields are
// written; existing values (including user-edited titles and zh_title) are
// preserved. Low-resolution covers are force-replaced from the scraped URL.
func Run(ctx context.Context, deps Dependencies, progress func(done, total int)) (Stats, error) {
	var stats Stats
	if deps.Store == nil || deps.ResolveInfo == nil {
		return stats, errors.New("rescrape: store and resolver are required")
	}
	download := deps.Download
	if download == nil {
		download = func(c context.Context, dir, code, url string) error {
			return cover.DownloadFromURL(c, dir, code, url)
		}
	}

	items, err := deps.Store.ListJavsForRescrape(ctx)
	if err != nil {
		return stats, fmt.Errorf("list jav items: %w", err)
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return stats, ctx.Err()
		}
		stats.Scanned++
		if !NeedsRescrape(&item, deps.CoverDir) {
			stats.AlreadyGood++
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(item.Code))
		scrapeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		info, err := deps.ResolveInfo(scrapeCtx, util.JavCodeCandidates{Censored: []string{code}, Uncensored: []string{code}})
		cancel()
		if err != nil || info == nil || !strings.EqualFold(strings.TrimSpace(info.Code), code) {
			stats.ScrapeFailed++
			continue
		}
		fixed, err := FillMissingMetadata(ctx, deps.Store, &item, info)
		if err != nil {
			stats.Errors++
			logging.Error("rescrape %s: fill metadata: %v", code, err)
		} else if fixed {
			stats.MetadataFixed++
		}
		if IsLowResCover(deps.CoverDir, code) && strings.TrimSpace(info.CoverURL) != "" {
			if err := download(ctx, deps.CoverDir, code, info.CoverURL); err != nil {
				stats.Errors++
				logging.Error("rescrape %s: download cover: %v", code, err)
			} else {
				stats.CoversFixed++
			}
		}
		if progress != nil {
			progress(stats.Scanned, len(items))
		}
	}
	return stats, nil
}

// FillMissingMetadata writes only empty fields, leaving user-edited values
// untouched. It never changes Title or ZhTitle. Exported so both the bulk
// maintenance job and the directory scanner can use the same safe semantics.
func FillMissingMetadata(ctx context.Context, store *dbpkg.Store, item *models.Jav, info *scrape.JavInfo) (bool, error) {
	updates := dbpkg.JavUpdateInput{}
	changed := false
	if item.ReleaseUnix <= 0 && info.ReleaseUnix > 0 {
		release := info.ReleaseUnix
		updates.ReleaseUnix = &release
		changed = true
	}
	if item.DurationMin <= 0 && info.DurationMin > 0 {
		duration := info.DurationMin
		updates.DurationMin = &duration
		changed = true
	}
	if changed {
		if _, err := store.UpdateJav(ctx, item.ID, updates, nil); err != nil {
			return false, fmt.Errorf("update jav id=%d: %w", item.ID, err)
		}
	}
	// 上游把 series / idols 写入改成接收 JavEnrichmentItem，内部用 sameMovie
	// （比对 code + release_unix）确认记录没被并发改动。
	// 上面的 UpdateJav 可能刚把 release_unix 写进库，快照必须用更新后的值，
	// 否则校验失败、series 静默丢失。这里统一构造一份给后续几步复用。
	releaseUnix := item.ReleaseUnix
	if updates.ReleaseUnix != nil {
		releaseUnix = *updates.ReleaseUnix
	}
	enrichItem := dbpkg.JavEnrichmentItem{
		ID:           item.ID,
		Code:         item.Code,
		ReleaseUnix:  releaseUnix,
		StudioID:     item.StudioID,
		SeriesID:     item.SeriesID,
		IsUncensored: item.IsUncensored,
	}
	if item.StudioID == nil && strings.TrimSpace(info.Studio) != "" {
		if _, err := store.UpdateJavStudioIfMissing(ctx, item.ID, info.Studio); err != nil {
			return changed, fmt.Errorf("update studio id=%d: %w", item.ID, err)
		}
		changed = true
	}
	if item.SeriesID == nil && strings.TrimSpace(info.Series) != "" {
		if _, err := store.UpdateJavSeriesIfMissing(ctx, enrichItem, info.Series); err != nil {
			return changed, fmt.Errorf("update series id=%d: %w", item.ID, err)
		}
		changed = true
	}
	// 演员：推荐打分里权重最高（同演员 3 分），缺失时补写。
	// 只在该作品还没有任何演员关联时写入，避免覆盖已有的人工修正。
	if item.IdolCount == 0 && len(info.Actors) > 0 {
		actorProvider := info.Provider
		if updated, err := store.AppendJavIdolsIfMissingForProvider(ctx, enrichItem, info.Actors, actorProvider); err != nil {
			return changed, fmt.Errorf("update idols id=%d: %w", item.ID, err)
		} else if updated {
			changed = true
		}
	}
	// 标签：冷门标签在打分里可能拿到 3 分以上，同样值得补。
	if item.TagCount == 0 && len(info.Tags) > 0 {
		if updated, err := store.AppendJavTagsIfMissing(ctx, item.ID, info.Tags, info.Provider); err != nil {
			return changed, fmt.Errorf("update tags id=%d: %w", item.ID, err)
		} else if updated {
			changed = true
		}
	}
	return changed, nil
}

// CoverPath is exported for tests and CLI reporting.
func CoverPath(coverDir, code string) string {
	path, _ := cover.FindPath(coverDir, code)
	return path
}
