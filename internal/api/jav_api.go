package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"javboss/internal/common"
	"javboss/internal/common/logging"
	dbpkg "javboss/internal/db"
	"javboss/internal/jav/scrape"
	"javboss/internal/jav/scrape/cover"
	"javboss/internal/jav/scrape/javdb"
	"javboss/internal/models"
	"javboss/internal/util"
)

type javFilterQuery struct {
	IdolIDs         []int64
	TagIDs          []int64
	Search          string
	Prefix          string
	StudioID        int64
	SeriesID        int64
	NoSeries        bool
	SoloOnly        bool
	ActorCounts     []int64
	MovieType       string
	FavoriteGroupID int64
	FavoriteRatings []float64
	// IncludeLocal mirrors the top-bar switch. Defaults to true so every existing
	// caller keeps the "only works with local files" behaviour; turning it off
	// lets works that only have metadata (e.g. starred from recommendations) show.
	IncludeLocal bool
}

func (q javFilterQuery) filters() dbpkg.JavSearchFilters {
	return dbpkg.JavSearchFilters{
		StudioID:        q.StudioID,
		SeriesID:        q.SeriesID,
		NoSeries:        q.NoSeries,
		SoloOnly:        q.SoloOnly,
		ActorCounts:     q.ActorCounts,
		MovieType:       q.MovieType,
		FavoriteGroupID: q.FavoriteGroupID,
		FavoriteRatings: q.FavoriteRatings,
		IncludeRemote:   !q.IncludeLocal,
	}
}

func parseJavFilterQuery(c *gin.Context) (javFilterQuery, bool) {
	query := javFilterQuery{
		IdolIDs:      parseInt64CSV(c.Query("idol_ids")),
		TagIDs:       parseInt64CSV(c.Query("tag_ids")),
		Search:       strings.TrimSpace(c.Query("search")),
		Prefix:       strings.TrimSpace(c.Query("prefix")),
		StudioID:     -1,
		SoloOnly:     queryBool(c, "solo", false),
		IncludeLocal: queryBool(c, "include_local", true),
	}
	// movie_type selects censored, uncensored, or unknown (NULL); omitted means all.
	query.MovieType = strings.TrimSpace(c.Query("movie_type"))
	switch query.MovieType {
	case "", "censored", "uncensored", "unknown":
	default:
		respondLocalizedError(c, http.StatusBadRequest, "影片类型无效", "Invalid movie type")
		return query, false
	}
	// actor_counts is a comma-separated OR filter of exact actress counts (0–5); 0 means no associated actresses.
	if raw := strings.TrimSpace(c.Query("actor_counts")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			count, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil || count < 0 || count > 5 {
				respondLocalizedError(c, http.StatusBadRequest, "女优数量无效", "Invalid actress count")
				return query, false
			}
			query.ActorCounts = append(query.ActorCounts, count)
		}
	}
	if studioParam := strings.TrimSpace(c.Query("studio_id")); studioParam != "" {
		parsed, err := strconv.ParseInt(studioParam, 10, 64)
		if err != nil || parsed < 0 {
			respondLocalizedError(c, http.StatusBadRequest, "片商 ID 无效", "Invalid studio ID")
			return query, false
		}
		query.StudioID = parsed
	}
	// series_id=-1 selects unknown series, 0 confirmed standalone works, and positive IDs a specific series.
	if seriesParam := strings.TrimSpace(c.Query("series_id")); seriesParam != "" {
		parsed, err := strconv.ParseInt(seriesParam, 10, 64)
		if err != nil || parsed < dbpkg.UnknownSeriesID {
			respondLocalizedError(c, http.StatusBadRequest, "系列 ID 无效", "Invalid series ID")
			return query, false
		}
		query.SeriesID = parsed
		query.NoSeries = parsed == 0
	}
	// favorite_ratings is a comma-separated list of exact half-point ratings (0.5–5).
	// Older links supply an inclusive range instead.
	if raw, present := c.GetQuery("favorite_ratings"); present {
		for _, part := range strings.Split(raw, ",") {
			rating, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
			if err != nil || !dbpkg.ValidJavFavoriteRating(rating) {
				respondLocalizedError(c, http.StatusBadRequest, "喜爱度无效", "Invalid favorite rating")
				return query, false
			}
			query.FavoriteRatings = append(query.FavoriteRatings, rating)
		}
		slices.Sort(query.FavoriteRatings)
		query.FavoriteRatings = slices.Compact(query.FavoriteRatings)
	} else if c.Query("favorite_rating_min") != "" || c.Query("favorite_rating_max") != "" {
		minRating, minErr := strconv.ParseFloat(strings.TrimSpace(c.Query("favorite_rating_min")), 64)
		maxRating, maxErr := strconv.ParseFloat(strings.TrimSpace(c.Query("favorite_rating_max")), 64)
		if minErr != nil || maxErr != nil || !dbpkg.ValidJavFavoriteRating(minRating) || !dbpkg.ValidJavFavoriteRating(maxRating) || minRating > maxRating {
			respondLocalizedError(c, http.StatusBadRequest, "喜爱度范围无效", "Invalid favorite rating range")
			return query, false
		}
		for rating := minRating; rating <= maxRating; rating += 0.5 {
			query.FavoriteRatings = append(query.FavoriteRatings, rating)
		}
	}
	if favoriteGroupParam := strings.TrimSpace(c.Query("favorite_group_id")); favoriteGroupParam != "" {
		parsed, err := strconv.ParseInt(favoriteGroupParam, 10, 64)
		if err != nil || parsed <= 0 {
			respondLocalizedError(c, http.StatusBadRequest, "收藏夹 ID 无效", "Invalid favorite group ID")
			return query, false
		}
		query.FavoriteGroupID = parsed
	}
	return query, true
}

// Random facets require a seed so their sample can match the displayed list.
func parseJavRandomSeed(c *gin.Context, required bool) (*int64, bool) {
	seedParam := strings.TrimSpace(c.Query("seed"))
	if seedParam == "" && !required {
		return nil, true
	}
	parsed, err := strconv.ParseInt(seedParam, 10, 64)
	if err != nil || parsed <= 0 {
		respondLocalizedError(c, http.StatusBadRequest, "随机种子无效", "Invalid random seed")
		return nil, false
	}
	return &parsed, true
}

// searchJav accepts sort=watched (longest first) or watched_asc (shortest first)
// for cumulative watch time; legacy play_count sort values are aliases.
// Use sort=video_count for most visible videos first or video_count_asc for fewest first.
func searchJav(c *gin.Context) {
	limit := queryInt(c, "limit", 100)
	offset := queryInt(c, "offset", 0)
	filterQuery, ok := parseJavFilterQuery(c)
	if !ok {
		return
	}
	sort := strings.TrimSpace(c.Query("sort"))
	seed, ok := parseJavRandomSeed(c, false)
	if !ok {
		return
	}

	items, total, err := dbpkg.Default().SearchJavWithPrefixFilters(c.Request.Context(), filterQuery.IdolIDs, filterQuery.TagIDs, filterQuery.Search, filterQuery.Prefix, sort, limit, offset, seed, nil, filterQuery.filters())
	if err != nil {
		logging.Error("SearchJav: %v", err)
		respondLocalizedError(c, http.StatusInternalServerError, "搜索 JAV 作品失败", "Failed to search JAV items")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"items": items,
		"total": total,
	})
}

func listJavFilterOptions(c *gin.Context) {
	filterQuery, ok := parseJavFilterQuery(c)
	if !ok {
		return
	}
	options, err := dbpkg.Default().ListJavFilterOptions(
		c.Request.Context(),
		filterQuery.IdolIDs,
		filterQuery.TagIDs,
		filterQuery.Search,
		filterQuery.Prefix,
		nil,
		filterQuery.filters(),
		dbpkg.JavFilterOptionSearches{
			Prefix: strings.TrimSpace(c.Query("prefix_search")),
			Idol:   strings.TrimSpace(c.Query("idol_search")),
			Tag:    strings.TrimSpace(c.Query("tag_search")),
			Studio: strings.TrimSpace(c.Query("studio_search")),
			Series: strings.TrimSpace(c.Query("series_search")),
		},
		queryInt(c, "option_limit", 120),
	)
	if err != nil {
		logging.Error("list JAV filter options: %v", err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载 JAV 筛选候选项失败", "Failed to load JAV filter options")
		return
	}
	c.JSON(http.StatusOK, options)
}

func listJavPrefixes(c *gin.Context) {
	items, err := dbpkg.Default().ListJavPrefixes(c.Request.Context(), nil)
	if err != nil {
		logging.Error("list jav prefixes error: %v", err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载 JAV 番号前缀失败", "Failed to load JAV code prefixes")
		return
	}
	if items == nil {
		items = []dbpkg.JavPrefixSummary{}
	}
	c.JSON(http.StatusOK, items)
}

func getJavJavDBURL(c *gin.Context) {
	code := strings.TrimSpace(c.Query("code"))
	if code == "" {
		respondLocalizedError(c, http.StatusBadRequest, "番号不能为空", "JAV code is required")
		return
	}

	javdbURL, err := scrape.LookupJavDBURLByCode(c.Request.Context(), code)
	if err != nil {
		if errors.Is(err, scrape.ErrNotFound) {
			respondLocalizedError(c, http.StatusNotFound, "未找到对应的 JavDB 页面", "JavDB page was not found")
			return
		}
		logging.Error("lookup javdb url code=%s: %v", code, err)
		respondLocalizedError(c, http.StatusInternalServerError, "查询 JavDB 页面失败", "Failed to look up the JavDB page")
		return
	}
	c.JSON(http.StatusOK, gin.H{"url": javdbURL})
}

func redirectJavAvsox(c *gin.Context) {
	code := strings.TrimSpace(c.Query("code"))
	if code == "" {
		respondLocalizedError(c, http.StatusBadRequest, "番号不能为空", "JAV code is required")
		return
	}

	detailURL, err := scrape.LookupAvsoxURLByCode(c.Request.Context(), code)
	if err != nil {
		if errors.Is(err, scrape.ErrNotFound) {
			respondLocalizedError(c, http.StatusNotFound, "未找到对应的 Avsox 详情页", "Avsox detail page was not found")
			return
		}
		logging.Error("lookup avsox redirect code=%s: %v", code, err)
		respondLocalizedError(c, http.StatusBadGateway, "查询 Avsox 详情页失败", "Failed to look up the Avsox detail page")
		return
	}
	c.Redirect(http.StatusFound, detailURL)
}

// getJavItem returns the detail used by reloads and direct detail links.
func getJavItem(c *gin.Context) {
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id <= 0 {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 作品 ID 无效", "Invalid JAV item ID")
		return
	}
	item, err := dbpkg.Default().GetJav(c.Request.Context(), id, nil)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			respondLocalizedError(c, http.StatusNotFound, "JAV 作品不存在", "JAV item was not found")
			return
		}
		logging.Error("get JAV item id=%d: %v", id, err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载 JAV 详情失败", "Failed to load JAV details")
		return
	}
	// The cover file can be replaced by a background scrape. Expose its mtime as
	// a version so the client requests the new image instead of a cached one.
	response := struct {
		*models.Jav
		CoverVersion int64 `json:"cover_version,omitempty"`
	}{Jav: item}
	if cfg := common.CurrentConfig(); cfg != nil {
		if path, ok := cover.FindPath(cfg.JavCoverDir, item.Code); ok {
			if info, err := os.Stat(path); err == nil {
				response.CoverVersion = info.ModTime().UnixNano()
			}
		}
	}
	c.JSON(http.StatusOK, response)
}

// getJavRelatedCover proxies JavDB recommendation thumbnails so they load
// even when the upstream host is blocked by browser filters.
func getJavRelatedCover(c *gin.Context) {
	raw := strings.TrimSpace(c.Query("url"))
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		respondLocalizedError(c, http.StatusBadRequest, "封面地址无效", "Invalid cover URL")
		return
	}
	if !strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".spfcas.com") {
		respondLocalizedError(c, http.StatusBadRequest, "封面地址无效", "Invalid cover URL")
		return
	}
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return http.ErrUseLastResponse
			}
			if !strings.HasSuffix(strings.ToLower(req.URL.Hostname()), ".spfcas.com") {
				return errors.New("invalid redirect host")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, parsed.String(), nil)
	if err != nil {
		respondLocalizedError(c, http.StatusBadGateway, "加载封面失败", "Failed to load cover")
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/*,*/*;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		respondLocalizedError(c, http.StatusBadGateway, "加载封面失败", "Failed to load cover")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respondLocalizedError(c, http.StatusBadGateway, "加载封面失败", "Failed to load cover")
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil || len(data) == 0 {
		respondLocalizedError(c, http.StatusBadGateway, "加载封面失败", "Failed to load cover")
		return
	}
	contentType := http.DetectContentType(data)
	c.Header("Cache-Control", "public, max-age=86400")
	c.Data(http.StatusOK, contentType, data)
}

type javResolveByCodeRequest struct {
	Code     string  `json:"code"`
	Title    string  `json:"title"`
	ZhTitle  string  `json:"zh_title"`
	Rating   float64 `json:"rating"`
	CoverURL string  `json:"cover_url"`
}

type javResolveDependencies struct {
	// 上游把候选番号从两个 []string 改成了 util.JavCodeCandidates 结构体
	resolveInfo   func(context.Context, util.JavCodeCandidates) (*scrape.JavInfo, error)
	downloadCover func(context.Context, string, string)
	onEnrichDone  func()
}

var javEnriching sync.Map

// resolveJavByCode returns a local JAV record for a code immediately. The
// recommendation's Chinese title is stored as zh_title so the detail modal can
// open right away; a background scrape then fills metadata and a full-size
// cover using the same provider chain as library items.
func resolveJavByCode(c *gin.Context) {
	resolveJavByCodeWithDeps(c, javResolveDependencies{
		resolveInfo:   scrape.ResolveJavByCodes,
		downloadCover: downloadJavCoverFromURL,
	})
}

func resolveJavByCodeWithDeps(c *gin.Context, deps javResolveDependencies) {
	var req javResolveByCodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "请求无效", "Invalid request")
		return
	}
	code := strings.ToUpper(strings.TrimSpace(req.Code))
	if code == "" {
		respondLocalizedError(c, http.StatusBadRequest, "番号不能为空", "JAV code is required")
		return
	}
	ctx := c.Request.Context()
	existing, err := dbpkg.Default().GetJavByCode(ctx, code)
	if err != nil {
		logging.Error("resolve jav by code %s: %v", code, err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载 JAV 失败", "Failed to load JAV")
		return
	}
	zhTitle := strings.TrimSpace(req.ZhTitle)
	if zhTitle == "" {
		zhTitle = strings.TrimSpace(req.Title)
	}

	// A complete local record needs no work; return it immediately.
	if existing != nil && !javNeedsRecommendationBackfill(existing) {
		c.JSON(http.StatusOK, gin.H{"id": existing.ID, "code": existing.Code, "created": false})
		return
	}

	var record *models.Jav
	created := false
	if existing != nil {
		record = existing
		if zhTitle != "" && existing.ZhTitle == "" {
			if _, err := dbpkg.Default().UpdateJav(ctx, record.ID, dbpkg.JavUpdateInput{ZhTitle: &zhTitle}, nil); err != nil {
				logging.Error("set zh title for jav id=%d: %v", record.ID, err)
			}
		}
	} else {
		info := &scrape.JavInfo{Code: code, Title: code, Rating: req.Rating, Provider: scrape.ProviderJavDBAPI}
		record, err = dbpkg.Default().SaveJavInfo(ctx, info)
		if err != nil {
			// A concurrent click may have created the record already.
			if concurrent, lookupErr := dbpkg.Default().GetJavByCode(ctx, code); lookupErr == nil && concurrent != nil {
				c.JSON(http.StatusOK, gin.H{"id": concurrent.ID, "code": concurrent.Code, "created": false})
				return
			}
			logging.Error("create jav for code %s: %v", code, err)
			respondLocalizedError(c, http.StatusInternalServerError, "创建 JAV 失败", "Failed to create JAV")
			return
		}
		created = true
		if zhTitle != "" {
			if _, err := dbpkg.Default().UpdateJav(ctx, record.ID, dbpkg.JavUpdateInput{ZhTitle: &zhTitle}, nil); err != nil {
				logging.Error("set zh title for jav id=%d: %v", record.ID, err)
			}
		}
		// The recommendation thumbnail keeps the modal from showing a broken
		// cover while the background scrape runs.
		if coverURL := strings.TrimSpace(req.CoverURL); coverURL != "" && deps.downloadCover != nil {
			deps.downloadCover(ctx, code, coverURL)
		}
	}

	c.JSON(http.StatusOK, gin.H{"id": record.ID, "code": record.Code, "created": created})

	// Scrape off the request path so the modal opens immediately. Set the
	// zh_title fallback from the recommendation before the scrape may clear it.
	if _, busy := javEnriching.LoadOrStore(record.ID, true); busy {
		return
	}
	go backgroundEnrichJav(record.ID, code, zhTitle, deps)
}

func backgroundEnrichJav(javID int64, code, zhTitle string, deps javResolveDependencies) {
	defer func() {
		javEnriching.Delete(javID)
		if deps.onEnrichDone != nil {
			deps.onEnrichDone()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	info, coverURL, scraped := resolveJavInfoForCode(ctx, code, javResolveByCodeRequest{}, code, deps)
	if !scraped {
		return
	}
	// persistEnrichedJav writes scraped metadata while preserving the
	// recommendation's Chinese title and the user's manual fields.
	persistEnrichedJav(ctx, javID, code, info, coverURL, zhTitle, deps)
}

// javNeedsRecommendationBackfill reports whether a record looks like a partial
// one created from a recommendation row (missing all scrape-only metadata).
func javNeedsRecommendationBackfill(item *models.Jav) bool {
	return item != nil && item.ReleaseUnix == 0 && item.DurationMin == 0 &&
		item.StudioID == nil && item.SeriesID == nil
}

// resolveJavInfoForCode runs the normal scrape chain and merges the result with
// recommendation data. Recommendation metadata is only a fallback when the
// scrape misses or is unavailable.
func resolveJavInfoForCode(ctx context.Context, code string, req javResolveByCodeRequest, title string, deps javResolveDependencies) (*scrape.JavInfo, string, bool) {
	coverURL := strings.TrimSpace(req.CoverURL)
	info := &scrape.JavInfo{Code: code, Title: title, Rating: req.Rating, Provider: scrape.ProviderJavDBAPI}
	if deps.resolveInfo == nil {
		return info, coverURL, false
	}
	scrapeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	scraped, err := deps.resolveInfo(scrapeCtx, util.JavCodeCandidates{Censored: []string{code}, Uncensored: []string{code}})
	switch {
	case err != nil:
		logging.Info("resolve jav by code %s: scrape failed, using recommendation metadata: %v", code, err)
	case scraped != nil && strings.EqualFold(strings.TrimSpace(scraped.Code), code):
		info = scraped
		info.Code = code
		if strings.TrimSpace(info.Title) == "" {
			info.Title = title
		}
		if info.Rating <= 0 {
			info.Rating = req.Rating
		}
		if fullCover := strings.TrimSpace(info.CoverURL); fullCover != "" {
			coverURL = fullCover
		}
		return info, coverURL, true
	}
	return info, coverURL, false
}

// persistEnrichedJav writes scraped metadata onto a recommendation-created
// record. The provider's original title replaces the placeholder code, while
// the recommendation's Chinese title stays in zh_title. Manual user fields are
// left untouched. The full-size cover replaces the recommendation thumbnail.
func persistEnrichedJav(ctx context.Context, javID int64, code string, info *scrape.JavInfo, coverURL, zhTitle string, deps javResolveDependencies) {
	item, err := dbpkg.Default().GetJav(ctx, javID, nil)
	if err != nil || item == nil {
		logging.Error("load jav id=%d for enrichment: %v", javID, err)
		return
	}
	updates := dbpkg.JavUpdateInput{}
	if scrapedTitle := strings.TrimSpace(info.Title); scrapedTitle != "" && !strings.EqualFold(scrapedTitle, code) {
		updates.Title = &scrapedTitle
	}
	if item.ReleaseUnix == 0 && info.ReleaseUnix > 0 {
		release := info.ReleaseUnix
		updates.ReleaseUnix = &release
	}
	if item.DurationMin == 0 && info.DurationMin > 0 {
		duration := info.DurationMin
		updates.DurationMin = &duration
	}
	// UpdateJav clears zh_title when the title changes; restore it afterwards.
	if zhTitle != "" {
		updates.ZhTitle = &zhTitle
	}
	if updates.Title != nil || updates.ReleaseUnix != nil || updates.DurationMin != nil || updates.ZhTitle != nil {
		if _, err := dbpkg.Default().UpdateJav(ctx, javID, updates, nil); err != nil {
			logging.Error("persist enrichment for jav id=%d: %v", javID, err)
		}
	}
	if studio := strings.TrimSpace(info.Studio); studio != "" {
		if _, err := dbpkg.Default().UpdateJavStudioIfMissing(ctx, javID, studio); err != nil {
			logging.Error("backfill studio for jav id=%d: %v", javID, err)
		}
	}
	// 上游把 series / idols 写入改成接收 JavEnrichmentItem 快照，内部用
	// sameMovie（比对 code + release_unix）确认「请求期间影片没被改动」。
	// 上面的 UpdateJav 可能已经改了 release_unix，所以必须以更新后的值构造快照，
	// 否则校验会失败、series 静默写不进去。
	enrichItem := dbpkg.JavEnrichmentItem{
		ID:           item.ID,
		Code:         item.Code,
		ReleaseUnix:  item.ReleaseUnix,
		StudioID:     item.StudioID,
		SeriesID:     item.SeriesID,
		IsUncensored: item.IsUncensored,
	}
	if updates.ReleaseUnix != nil {
		enrichItem.ReleaseUnix = *updates.ReleaseUnix
	}
	if series := strings.TrimSpace(info.Series); series != "" {
		if _, err := dbpkg.Default().UpdateJavSeriesIfMissing(ctx, enrichItem, series); err != nil {
			logging.Error("backfill series for jav id=%d: %v", javID, err)
		}
	}
	// Recommendation rows are created without actresses, tags or sample images,
	// so the enrichment pass has to fill them in as well or the detail modal
	// keeps showing an empty record.
	if len(info.Actors) > 0 {
		if _, err := dbpkg.Default().AppendJavIdolsIfMissingForProvider(ctx, enrichItem, info.Actors, info.Provider); err != nil {
			logging.Error("backfill idols for jav id=%d: %v", javID, err)
		}
	}
	if images := javSampleImagesToModel(info); len(images) > 0 {
		if _, err := dbpkg.Default().SetJavSampleImagesIfEmpty(ctx, javID, images); err != nil {
			logging.Error("backfill sample images for jav id=%d: %v", javID, err)
		}
	}
	if coverURL != "" && deps.downloadCover != nil {
		deps.downloadCover(ctx, code, coverURL)
	}
}

func listSimilarJavs(c *gin.Context) {
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id <= 0 {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 作品 ID 无效", "Invalid JAV item ID")
		return
	}
	limit := 5
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > 5 {
		limit = 5
	}
	includeLocal := true
	if raw := strings.TrimSpace(c.Query("include_local")); raw != "" {
		includeLocal = raw == "1" || strings.EqualFold(raw, "true")
	}
	items, err := dbpkg.Default().ListSimilarJavs(c.Request.Context(), id, limit, includeLocal)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			respondLocalizedError(c, http.StatusNotFound, "JAV 作品不存在", "JAV item was not found")
			return
		}
		logging.Error("list similar JAV id=%d: %v", id, err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载相似推荐失败", "Failed to load similar recommendations")
		return
	}
	if !includeLocal && len(items) < limit {
		// The library usually holds few items without local files; widen the
		// pool instead of returning the same handful for every movie.
		if wider, widerErr := dbpkg.Default().ListSimilarJavs(c.Request.Context(), id, limit, true); widerErr == nil && len(wider) > len(items) {
			items = wider
		}
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "note": ""})
}

type javSimilarFreshItem struct {
	ID             int64                    `json:"id"`
	Code           string                   `json:"code"`
	Title          string                   `json:"title"`
	ZhTitle        string                   `json:"zh_title"`
	Rating         float64                  `json:"rating"`
	JLRating       float64                  `json:"jl_rating"`
	FavoriteRating float64                  `json:"favorite_rating"`
	CoverURL       string                   `json:"cover_url"`
	Local          bool                     `json:"local"`
	Reasons        []dbpkg.JavSimilarReason `json:"reasons,omitempty"`
	// External marks rows that only exist on the online site; the client opens
	// them through /jav/by-code because they have no library id.
	External bool `json:"external,omitempty"`
}

type javSimilarFreshEntry struct {
	SourceID  int64                 `json:"source_id"`
	Day       string                `json:"day"`
	Items     []javSimilarFreshItem `json:"items"`
	FetchedAt time.Time             `json:"fetched_at"`
}

var (
	javSimilarFreshMu    sync.Mutex
	javSimilarFreshToday = make(map[int64]javSimilarFreshEntry)
	javSimilarFreshLast  = make(map[int64]javSimilarFreshEntry)
)

// respondSimilarLocal serves library-based recommendations when no online
// cache exists for the code. There is no upstream fallback any more, so the
// response carries no explanatory note.
func respondSimilarLocal(c *gin.Context, id int64, includeLocal bool) {
	items, err := dbpkg.Default().ListSimilarJavs(c.Request.Context(), id, 5, includeLocal)
	if err != nil {
		logging.Error("list local similar jav id=%d: %v", id, err)
		respondLocalizedError(c, http.StatusBadGateway, "暂时无法获取推荐", "Failed to load recommendations")
		return
	}
	// 关闭「含本地」时必须严格只返回本地没有的作品。
	// 这里以前有一段「结果不足 5 条就改用含本地的结果补齐」的兜底，
	// 实际效果是把过滤整个绕过了：库里大部分作品都有本地文件时，
	// 用户会看到满屏本地已有的推荐，与开关状态相悖。宁可变少也不越权。
	if items == nil {
		items = []dbpkg.JavSimilarItem{}
	}
	note := ""
	if !includeLocal && len(items) == 0 {
		note = "本地库中没有匹配且未入库的作品，可勾选「含本地」查看全部推荐"
	}
	c.JSON(http.StatusOK, gin.H{
		"items":    items,
		"stale":    false,
		"cached":   false,
		"degraded": false,
		"day":      time.Now().Format("2006-01-02"),
		"note":     note,
	})
}

func listSimilarJavsFresh(c *gin.Context) {
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id <= 0 {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 作品 ID 无效", "Invalid JAV item ID")
		return
	}
	includeLocal := true
	if raw := strings.TrimSpace(c.Query("include_local")); raw != "" {
		includeLocal = raw == "1" || strings.EqualFold(raw, "true")
	}
	refresh := strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "1") ||
		strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "true")
	loadSimilarCacheFromDisk()

	source, err := dbpkg.Default().GetJav(c.Request.Context(), id, nil)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			respondLocalizedError(c, http.StatusNotFound, "JAV 作品不存在", "JAV item was not found")
			return
		}
		logging.Error("load similar source jav id=%d: %v", id, err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载相似推荐失败", "Failed to load similar recommendations")
		return
	}
	if strings.TrimSpace(source.Code) == "" {
		respondLocalizedError(c, http.StatusBadRequest, "该作品缺少番号", "This JAV item has no code")
		return
	}

	// The operator-scraped cache is the only external source: it is built from
	// a real browser session, never expires, and survives rebuilds. Refresh
	// forces a re-read from disk so a freshly scraped file takes effect
	// without restarting the server.
	if entry, ok := lookupOnlineRelated(source.Code, refresh); ok {
		if respondOnlineRelated(c, id, source.Code, entry, includeLocal) {
			return
		}
	}

	day := time.Now().Format("2006-01-02")
	javSimilarFreshMu.Lock()
	todayEntry, hasToday := javSimilarFreshToday[id]
	hasToday = hasToday && todayEntry.Day == day
	lastEntry, hasLast := javSimilarFreshLast[id]
	javSimilarFreshMu.Unlock()

	if hasToday {
		respondJavSimilarFresh(c, todayEntry, includeLocal, false, true, "")
		return
	}
	if hasLast {
		respondJavSimilarFresh(c, lastEntry, includeLocal, true, true, "")
		return
	}
	respondSimilarLocal(c, id, includeLocal)
}

func mapJavSimilarFresh(ctx context.Context, related []scrape.RelatedMovie) []javSimilarFreshItem {
	codes := make([]string, 0, len(related))
	for _, item := range related {
		if code := strings.TrimSpace(item.Code); code != "" {
			codes = append(codes, code)
		}
	}
	rows, err := dbpkg.Default().ListJavsByCodes(ctx, codes)
	if err != nil {
		logging.Error("map similar codes: %v", err)
	}
	byCode := make(map[string]dbpkg.JavCodeInfo, len(rows))
	for _, row := range rows {
		byCode[strings.ToUpper(strings.TrimSpace(row.Code))] = row
	}
	items := make([]javSimilarFreshItem, 0, len(related))
	for _, relatedItem := range related {
		item := javSimilarFreshItem{
			Code:     strings.TrimSpace(relatedItem.Code),
			Title:    strings.TrimSpace(relatedItem.Title),
			ZhTitle:  strings.TrimSpace(relatedItem.ZhTitle),
			Rating:   relatedItem.Rating,
			CoverURL: relatedItem.CoverURL,
		}
		if local, ok := byCode[strings.ToUpper(item.Code)]; ok {
			item.ID = local.ID
			item.FavoriteRating = local.FavoriteRating
			item.Local = local.HasLocal
			if zhTitle := strings.TrimSpace(local.ZhTitle); zhTitle != "" {
				item.ZhTitle = zhTitle
			}
			if title := strings.TrimSpace(local.Title); title != "" && item.Title == "" {
				item.Title = title
			}
		}
		items = append(items, item)
	}
	return items
}

func respondJavSimilarFresh(c *gin.Context, entry javSimilarFreshEntry, includeLocal, stale, cached bool, note string) {
	items := make([]javSimilarFreshItem, 0, len(entry.Items))
	for _, item := range entry.Items {
		if !includeLocal && item.Local {
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(left, right int) bool {
		if items[left].Rating != items[right].Rating {
			return items[left].Rating > items[right].Rating
		}
		return items[left].FavoriteRating > items[right].FavoriteRating
	})
	if len(items) > 5 {
		items = items[:5]
	}
	payload := gin.H{
		"items":      items,
		"stale":      stale,
		"cached":     cached,
		"day":        entry.Day,
		"fetched_at": entry.FetchedAt.Format(time.RFC3339),
	}
	if note != "" {
		payload["error"] = note
	}
	c.JSON(http.StatusOK, payload)
}

// POST /jav/items/:id/sample-images?refresh=1 shuffles providers and looks for a different image list.
func resolveJavSampleImages(c *gin.Context) {
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id <= 0 {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 作品 ID 无效", "Invalid JAV item ID")
		return
	}

	item, err := dbpkg.Default().GetJav(c.Request.Context(), id, nil)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			respondLocalizedError(c, http.StatusNotFound, "JAV 作品不存在", "JAV item was not found")
			return
		}
		logging.Error("get JAV sample images item id=%d: %v", id, err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载剧照失败", "Failed to load stills")
		return
	}
	refresh := queryBool(c, "refresh", false)
	if !refresh && len(item.SampleImages) > 0 && !item.SampleImages.IsNotFound() {
		c.JSON(http.StatusOK, gin.H{"sample_images": item.SampleImages})
		return
	}

	lookup := scrape.LookupJavByCode
	if item.ReleaseUnix > 0 {
		lookup = func(ctx context.Context, code string, provider scrape.Provider) (*scrape.JavInfo, error) {
			return scrape.LookupJavByCodeAndDate(ctx, code, provider, item.ReleaseUnix)
		}
	}
	images, lookupErr := lookupJavSampleImagesByProvider(
		c.Request.Context(),
		item,
		refresh,
		lookup,
		validateJavSampleImageDetailURL,
	)
	if len(images) == 0 {
		if lookupErr != nil {
			logging.Error("lookup JAV sample images code=%s: %v", item.Code, lookupErr)
			respondLocalizedError(c, http.StatusBadGateway, "剧照来源暂时不可用，请稍后重试", "Still image providers are temporarily unavailable; try again later")
			return
		}
		if refresh {
			if len(item.SampleImages) > 0 && !item.SampleImages.IsNotFound() {
				respondLocalizedError(c, http.StatusNotFound, "未找到其他可用的剧照", "No alternative stills found")
				return
			}
			respondLocalizedError(c, http.StatusNotFound, "未找到可用的剧照", "No stills found")
			return
		}
		if err := dbpkg.Default().MarkJavSampleImagesNotFound(c.Request.Context(), item.ID); err != nil {
			logging.Error("mark JAV sample images not found id=%d code=%s: %v", item.ID, item.Code, err)
			respondLocalizedError(c, http.StatusInternalServerError, "保存剧照查询状态失败", "Failed to save still image lookup state")
			return
		}
		c.JSON(http.StatusOK, gin.H{"sample_images": models.NewJavSampleImagesNotFound()})
		return
	}

	stored, err := dbpkg.Default().SaveJavSampleImages(c.Request.Context(), item.ID, images, refresh)
	if err != nil {
		logging.Error("save JAV sample images id=%d code=%s: %v", item.ID, item.Code, err)
		respondLocalizedError(c, http.StatusInternalServerError, "保存剧照失败", "Failed to save stills")
		return
	}
	c.JSON(http.StatusOK, gin.H{"sample_images": stored})
}

type javSampleImageLookupFunc func(context.Context, string, scrape.Provider) (*scrape.JavInfo, error)
type javSampleImageURLValidator func(context.Context, string) (bool, error)

func lookupJavSampleImagesByProvider(
	ctx context.Context,
	item *models.Jav,
	refresh bool,
	lookup javSampleImageLookupFunc,
	validateURL javSampleImageURLValidator,
) (models.JavSampleImages, error) {
	code := item.Code
	if strings.TrimSpace(code) == "" || lookup == nil {
		return models.JavSampleImages{}, nil
	}

	var lookupErrors []error
	// 采样图供应商顺序与上游保持一致（测试逐项锁定了每个用例的 provider 集合）：
	//   - FC2 只用 FreeJavBT（只有它支持 FC2 采样图解析）
	//   - 有码默认 javmenu / javbus
	//   - 无码默认 javbus / javmenu
	// 上游新增了 FC2 归一化与刷新时随机打散顺序。
	providers := []scrape.Provider{scrape.ProviderJavMenu, scrape.ProviderJavBus}
	fc2, isFC2 := util.NormalizeFC2Code(code)
	if isFC2 {
		code = fc2
		providers = []scrape.Provider{scrape.ProviderFreeJavBT}
	} else if item.IsUncensored != nil && *item.IsUncensored {
		providers = []scrape.Provider{scrape.ProviderJavBus, scrape.ProviderJavMenu}
	}
	if refresh && !isFC2 {
		rand.Shuffle(len(providers), func(i, j int) {
			providers[i], providers[j] = providers[j], providers[i]
		})
	}
	for _, provider := range providers {
		info, err := lookup(ctx, code, provider)
		if err != nil {
			if !errors.Is(err, scrape.ErrNotFound) {
				lookupErrors = append(lookupErrors, fmt.Errorf("%s: %w", provider.String(), err))
			}
			continue
		}
		images := javSampleImagesToModel(info)
		// A shuffle can still put the current source first.
		if len(images) == 0 || (refresh && slices.Equal(images, item.SampleImages)) {
			continue
		}

		detailURL := lastJavSampleImageDetailURL(images)
		if detailURL == "" || validateURL == nil {
			continue
		}
		valid, err := validateURL(ctx, detailURL)
		if err != nil {
			lookupErrors = append(lookupErrors, fmt.Errorf("%s sample image validation: %w", provider.String(), err))
			continue
		}
		if !valid {
			logging.Info("skip invalid JAV sample images provider=%s detail_url=%s", provider.String(), detailURL)
			continue
		}
		return images, nil
	}
	return models.JavSampleImages{}, errors.Join(lookupErrors...)
}

func lastJavSampleImageDetailURL(images models.JavSampleImages) string {
	for index := len(images) - 1; index >= 0; index-- {
		if detailURL := strings.TrimSpace(images[index].DetailURL); detailURL != "" {
			return detailURL
		}
	}
	return ""
}

func validateJavSampleImageDetailURL(ctx context.Context, detailURL string) (bool, error) {
	detailURL = strings.TrimSpace(detailURL)
	parsed, err := url.Parse(detailURL)
	if err != nil || parsed == nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return false, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, detailURL, nil)
	if err != nil {
		return false, fmt.Errorf("build request: %w", err)
	}
	util.SetJavImageRequestHeaders(req)

	resp, err := util.DefaultCachedHTTPClient().Do(req)
	if err != nil {
		return false, fmt.Errorf("request image: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
	case http.StatusNotFound, http.StatusGone:
		return false, nil
	default:
		return false, fmt.Errorf("image returned %s", resp.Status)
	}

	body, _ := javdb.DecodeImageBody(resp.Body)
	header, err := io.ReadAll(io.LimitReader(body, 512))
	if err != nil {
		return false, fmt.Errorf("read image header: %w", err)
	}
	if len(header) == 0 {
		return false, nil
	}
	detectedType := strings.ToLower(http.DetectContentType(header))
	if strings.HasPrefix(detectedType, "image/") {
		return true, nil
	}
	declaredType := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	return strings.HasPrefix(declaredType, "image/") && detectedType == "application/octet-stream", nil
}

func javSampleImagesToModel(info *scrape.JavInfo) models.JavSampleImages {
	if info == nil {
		return models.JavSampleImages{}
	}
	images := make(models.JavSampleImages, 0, len(info.SampleImages))
	seen := make(map[string]struct{}, len(info.SampleImages))
	for _, image := range info.SampleImages {
		thumbnailURL := strings.TrimSpace(image.ThumbnailURL)
		detailURL := strings.TrimSpace(image.DetailURL)
		if thumbnailURL == "" {
			thumbnailURL = detailURL
		}
		if detailURL == "" {
			detailURL = thumbnailURL
		}
		if thumbnailURL == "" {
			continue
		}
		key := thumbnailURL + "\x00" + detailURL
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		images = append(images, models.JavSampleImage{
			ThumbnailURL: thumbnailURL,
			DetailURL:    detailURL,
		})
	}
	return images
}

// listJavTagFilterOptions accepts the same filters as GET /jav (search,
// idol_ids, tag_ids, prefix, studio_id, series_id, solo, actor_counts, movie_type,
// favorite_group_id, favorite_ratings). With sort=random it requires seed
// and counts only the first limit works in that deterministic sample. Otherwise
// it ignores pagination and sort. Zero-count tags and AND tag semantics are retained.
func listJavTagFilterOptions(c *gin.Context) {
	query, ok := parseJavFilterQuery(c)
	if !ok {
		return
	}
	random := strings.EqualFold(strings.TrimSpace(c.Query("sort")), "random")
	seed, ok := parseJavRandomSeed(c, random)
	if !ok {
		return
	}
	if !random {
		seed = nil
	}
	tags, err := dbpkg.Default().ListJavTagFilterOptions(c.Request.Context(), query.IdolIDs, query.TagIDs, query.Search, query.Prefix, query.filters(), seed, queryInt(c, "limit", 100))
	if err != nil {
		logging.Error("list JAV tag filter options: %v", err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载 JAV 标签失败", "Failed to load JAV tags")
		return
	}
	if tags == nil {
		tags = []dbpkg.JavTagCount{}
	}
	c.JSON(http.StatusOK, tags)
}

func listJavTags(c *gin.Context) {
	tags, err := dbpkg.Default().ListJavTags(c.Request.Context(), nil)
	if err != nil {
		logging.Error("list jav tags error: %v", err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载 JAV 标签失败", "Failed to load JAV tags")
		return
	}
	if tags == nil {
		tags = []dbpkg.JavTagCount{}
	}
	c.JSON(http.StatusOK, tags)
}

func organizeJavTags(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()

	genres, err := scrape.FetchJavBusGenreCategories(ctx)
	if err != nil {
		logging.Error("fetch javbus tag categories error: %v", err)
		respondLocalizedError(c, http.StatusBadGateway, "读取 JavBus 标签分类失败，请确认网络或代理可访问 JavBus", "Failed to read JavBus tag categories; check JavBus network or proxy access")
		return
	}
	result, err := dbpkg.Default().OrganizeJavTagCategories(ctx, genres)
	if err != nil {
		logging.Error("organize jav tag categories error: %v", err)
		respondLocalizedError(c, http.StatusInternalServerError, "整理 JAV 标签分类失败", "Failed to organize JAV tag categories")
		return
	}
	c.JSON(http.StatusOK, result)
}

func listJavTagCategories(c *gin.Context) {
	categories, err := dbpkg.Default().ListJavTagCategories(c.Request.Context())
	if err != nil {
		logging.Error("list jav tag categories error: %v", err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载 JAV 标签分类失败", "Failed to load JAV tag categories")
		return
	}
	if categories == nil {
		categories = []models.JavTagCategory{}
	}
	c.JSON(http.StatusOK, categories)
}

func createJavTagCategory(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "创建标签分类请求无效", "Invalid tag category creation request")
		return
	}
	category, err := dbpkg.Default().CreateJavTagCategory(c.Request.Context(), req.Name)
	if err != nil {
		logging.Error("create jav tag category error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "创建标签分类失败，名称可能为空或已存在", "Failed to create tag category; the name may be empty or already exist")
		return
	}
	c.JSON(http.StatusCreated, category)
}

func reorderJavTagCategories(c *gin.Context) {
	var req struct {
		CategoryIDs []int64 `json:"category_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "调整标签分类顺序请求无效", "Invalid tag category reorder request")
		return
	}
	if err := dbpkg.Default().ReorderJavTagCategories(c.Request.Context(), req.CategoryIDs); err != nil {
		logging.Error("reorder jav tag categories error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "调整标签分类顺序失败", "Failed to reorder tag categories")
		return
	}
	c.Status(http.StatusNoContent)
}

func renameJavTagCategory(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		respondLocalizedError(c, http.StatusBadRequest, "标签分类 ID 无效", "Invalid tag category ID")
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "修改标签分类请求无效", "Invalid tag category update request")
		return
	}
	if err := dbpkg.Default().RenameJavTagCategory(c.Request.Context(), id, req.Name); err != nil {
		logging.Error("rename jav tag category error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "修改标签分类失败，名称可能为空或已存在", "Failed to rename tag category; the name may be empty or already exist")
		return
	}
	c.Status(http.StatusNoContent)
}

func deleteJavTagCategory(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		respondLocalizedError(c, http.StatusBadRequest, "标签分类 ID 无效", "Invalid tag category ID")
		return
	}
	if err := dbpkg.Default().DeleteJavTagCategory(c.Request.Context(), id); err != nil {
		logging.Error("delete jav tag category error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "删除标签分类失败", "Failed to delete tag category")
		return
	}
	c.Status(http.StatusNoContent)
}

func assignJavTagsCategory(c *gin.Context) {
	var req struct {
		TagIDs     []int64 `json:"tag_ids"`
		CategoryID *int64  `json:"category_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "批量调整标签分类请求无效", "Invalid batch tag category request")
		return
	}
	if err := dbpkg.Default().AssignJavTagsCategory(c.Request.Context(), req.TagIDs, req.CategoryID); err != nil {
		logging.Error("assign jav tag category error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "批量调整标签分类失败", "Failed to assign tag categories")
		return
	}
	c.Status(http.StatusNoContent)
}

type javMetadataRequest struct {
	StudioName   string          `json:"studio_name"`
	SeriesName   string          `json:"series_name"`
	IsUncensored json.RawMessage `json:"is_uncensored"`
	StudioID     *int64          `json:"studio_id"`
	SeriesID     *int64          `json:"series_id"`
	NoSeries     *bool           `json:"no_series"`
}

// Omitted fields remain unchanged. A null movie type resets it to unknown.
func (req javMetadataRequest) metadataInput() (dbpkg.JavUpdateInput, error) {
	input := dbpkg.JavUpdateInput{StudioID: req.StudioID, StudioName: req.StudioName, SeriesID: req.SeriesID, SeriesName: req.SeriesName, NoSeries: req.NoSeries}
	if req.IsUncensored != nil {
		if err := json.Unmarshal(req.IsUncensored, &input.IsUncensored); err != nil {
			return input, err
		}
		input.ClearMovieType = input.IsUncensored == nil
	}
	return input, nil
}

// PATCH /jav/items accepts ids and optional studio_id/studio_name, series_id/series_name,
// no_series and is_uncensored. Zero IDs clear links. Set no_series=false to reset a standalone work.
func updateJavMetadataBatch(c *gin.Context) {
	var req struct {
		javMetadataRequest
		IDs []int64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "批量编辑请求无效", "Invalid bulk edit request")
		return
	}
	input, err := req.metadataInput()
	if err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "影片类型无效", "Invalid movie type")
		return
	}
	count, err := dbpkg.Default().UpdateJavMetadataBatch(c.Request.Context(), req.IDs, input)
	if err != nil {
		logging.Error("batch update jav metadata: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "批量编辑失败，请检查所选作品、片商和系列。未保存任何修改。", "Bulk edit failed. Check the selected works, studio and series. No changes were saved.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"updated": count})
}

type javItemUpdateRequest struct {
	javMetadataRequest
	IdolNames         []string `json:"idol_names"`
	ScrapedTagNames   []string `json:"scraped_tag_names"`
	UserTagNames      []string `json:"tag_names"`
	Title             *string  `json:"title"`
	ZhTitle           *string  `json:"zh_title"`
	CoverURL          *string  `json:"cover_url"`
	TagIDs            *[]int64 `json:"tag_ids"`
	IdolIDs           *[]int64 `json:"idol_ids"`
	ScrapedTagIDs     *[]int64 `json:"scraped_tag_ids"`
	ReleaseDate       *string  `json:"release_date"`
	DurationMin       *int     `json:"duration_min"`
	FavoriteRating    *float64 `json:"favorite_rating"`
	CoverCropPosition *float64 `json:"cover_crop_position"`
}

// PUT accepts the same optional filter parameters as GET /jav. When supplied,
// matches_filter reports membership after saving, independent of pagination.
func updateJavItem(c *gin.Context) {
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id <= 0 {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 作品 ID 无效", "Invalid JAV item ID")
		return
	}

	filterQuery, ok := parseJavFilterQuery(c)
	if !ok {
		return
	}
	var req javItemUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "修改 JAV 信息请求无效", "Invalid JAV item update request")
		return
	}

	input, err := req.metadataInput()
	if err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "影片类型无效", "Invalid movie type")
		return
	}

	var releaseUnix *int64
	if req.ReleaseDate != nil {
		parsed, err := parseJavEditReleaseUnix(*req.ReleaseDate)
		if err != nil {
			respondLocalizedError(c, http.StatusBadRequest, "发行日期格式必须为 YYYY-MM-DD", "Release date must use the YYYY-MM-DD format")
			return
		}
		releaseUnix = &parsed
	}

	if req.CoverURL != nil {
		coverURL := strings.TrimSpace(*req.CoverURL)
		if coverURL != "" {
			cfg := common.CurrentConfig()
			if cfg == nil {
				respondLocalizedError(c, http.StatusInternalServerError, "应用配置尚未加载", "Application configuration is not loaded")
				return
			}
			item, err := dbpkg.Default().GetJav(c.Request.Context(), id, nil)
			if err != nil {
				logging.Error("get jav for cover update error: %v", err)
				respondLocalizedError(c, http.StatusBadRequest, "读取 JAV 作品信息失败", "Failed to load the JAV item")
				return
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
			defer cancel()
			if err := cover.DownloadFromURL(ctx, cfg.JavCoverDir, item.Code, coverURL); err != nil {
				respondLocalizedError(c, http.StatusBadRequest, "下载 JAV 封面失败，请检查图片地址", "Failed to download the JAV cover; check the image URL")
				return
			}
		}
	}

	input.IdolNames = req.IdolNames
	input.ScrapedTagNames = req.ScrapedTagNames
	input.UserTagNames = req.UserTagNames
	input.Title = req.Title
	input.ZhTitle = req.ZhTitle
	input.IdolIDs = req.IdolIDs
	input.UserTagIDs = req.TagIDs
	input.ScrapedTagIDs = req.ScrapedTagIDs
	input.ReleaseUnix = releaseUnix
	input.DurationMin = req.DurationMin
	input.FavoriteRating = req.FavoriteRating
	input.CoverCropPosition = req.CoverCropPosition
	updated, err := dbpkg.Default().UpdateJav(c.Request.Context(), id, input, nil)
	if err != nil {
		logging.Error("update jav item error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "保存 JAV 作品信息失败", "Failed to save JAV item information")
		return
	}
	if c.Request.URL.RawQuery != "" {
		matches, err := dbpkg.Default().JavMatchesFilter(c.Request.Context(), id, filterQuery.IdolIDs, filterQuery.TagIDs, filterQuery.Search, filterQuery.Prefix, filterQuery.filters())
		if err == nil {
			c.JSON(http.StatusOK, struct {
				*models.Jav
				MatchesFilter bool `json:"matches_filter"`
			}{updated, matches})
			return
		}
		// The edit already committed. Let the client recheck the full list.
		logging.Error("check saved jav filter id=%d: %v", id, err)
	}
	c.JSON(http.StatusOK, updated)
}

func parseJavEditReleaseUnix(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return 0, errors.New("release_date must be YYYY-MM-DD")
	}
	return t.Unix(), nil
}

func createJavTag(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "创建 JAV 标签请求无效", "Invalid JAV tag creation request")
		return
	}

	tag, err := dbpkg.Default().CreateJavTag(c.Request.Context(), req.Name)
	if err != nil {
		logging.Error("create jav tag error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "创建 JAV 标签失败，标签名称可能为空或已存在", "Failed to create JAV tag; the name may be empty or already exist")
		return
	}
	c.JSON(http.StatusCreated, dbpkg.JavTagCount{
		ID:             tag.ID,
		Name:           tag.Name,
		SimplifiedName: util.SimplifyChineseName(tag.Name),
		Provider:       tag.Provider,
		Count:          0,
	})
}

func createJavScrapedTag(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "创建刮削标签请求无效", "Invalid scraped tag creation request")
		return
	}

	tag, err := dbpkg.Default().CreateJavScrapedTag(c.Request.Context(), req.Name)
	if err != nil {
		logging.Error("create scraped jav tag error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "创建刮削标签失败，标签名称可能为空", "Failed to create scraped tag; the name may be empty")
		return
	}
	c.JSON(http.StatusCreated, dbpkg.JavTagCount{
		ID:             tag.ID,
		Name:           tag.Name,
		SimplifiedName: util.SimplifyChineseName(tag.Name),
		Provider:       int(scrape.ProviderManualScrape),
		Count:          0,
	})
}

func renameJavTag(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 标签 ID 无效", "Invalid JAV tag ID")
		return
	}

	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "重命名 JAV 标签请求无效", "Invalid JAV tag rename request")
		return
	}

	if err := dbpkg.Default().RenameJavTag(c.Request.Context(), id, req.Name); err != nil {
		logging.Error("rename jav tag error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "重命名 JAV 标签失败，标签名称可能为空或已存在", "Failed to rename JAV tag; the name may be empty or already exist")
		return
	}
	c.Status(http.StatusNoContent)
}

func deleteJavTag(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 标签 ID 无效", "Invalid JAV tag ID")
		return
	}

	if err := dbpkg.Default().DeleteJavTag(c.Request.Context(), id); err != nil {
		logging.Error("delete jav tag error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "删除 JAV 标签失败", "Failed to delete JAV tag")
		return
	}
	c.Status(http.StatusNoContent)
}

type javTagRequest struct {
	JavIDs []int64 `json:"jav_ids"`
	TagID  int64   `json:"tag_id"`
}

type javTagsReplaceRequest struct {
	JavIDs []int64 `json:"jav_ids"`
	TagIDs []int64 `json:"tag_ids"`
}

type javTagsBatchDeleteRequest struct {
	TagIDs []int64 `json:"tag_ids"`
}

func addJavTagsToItems(c *gin.Context) {
	var req struct {
		batchTagRequest
		JavIDs []int64 `json:"jav_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "添加 JAV 标签请求无效", "Invalid add-JAV-tag request")
		return
	}
	err := dbpkg.Default().AddJavTagsBatch(c.Request.Context(), req.JavIDs, req.ids())
	if err != nil {
		logging.Error("add jav tags: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "添加 JAV 标签失败", "Failed to add JAV tags")
		return
	}
	c.Status(http.StatusNoContent)
}

func removeJavTagsFromItems(c *gin.Context) {
	var req javTagRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "移除 JAV 标签请求无效", "Invalid remove-JAV-tag request")
		return
	}
	if req.TagID <= 0 {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 标签 ID 无效", "Invalid JAV tag ID")
		return
	}
	if err := dbpkg.Default().RemoveJavTagFromJavs(c.Request.Context(), req.TagID, req.JavIDs); err != nil {
		logging.Error("remove jav tag error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "移除 JAV 标签失败", "Failed to remove JAV tag")
		return
	}
	c.Status(http.StatusNoContent)
}

func replaceJavTagsForItems(c *gin.Context) {
	var req javTagsReplaceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "更新 JAV 标签请求无效", "Invalid JAV tag update request")
		return
	}
	if len(req.JavIDs) == 0 {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 作品 ID 不能为空", "JAV item IDs are required")
		return
	}
	if err := dbpkg.Default().ReplaceJavUserTags(c.Request.Context(), req.JavIDs, req.TagIDs); err != nil {
		logging.Error("replace jav tags error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "更新 JAV 标签失败", "Failed to update JAV tags")
		return
	}
	c.Status(http.StatusNoContent)
}

func deleteJavTagsBatch(c *gin.Context) {
	var req javTagsBatchDeleteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondLocalizedError(c, http.StatusBadRequest, "批量删除 JAV 标签请求无效", "Invalid batch JAV tag deletion request")
		return
	}
	if len(req.TagIDs) == 0 {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 标签 ID 不能为空", "JAV tag IDs are required")
		return
	}
	if err := dbpkg.Default().DeleteJavTags(c.Request.Context(), req.TagIDs); err != nil {
		logging.Error("delete jav tags error: %v", err)
		respondLocalizedError(c, http.StatusBadRequest, "批量删除 JAV 标签失败", "Failed to delete JAV tags")
		return
	}
	c.Status(http.StatusNoContent)
}
