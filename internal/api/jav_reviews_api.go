package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"javboss/internal/common/logging"
	dbpkg "javboss/internal/db"
	"javboss/internal/jav/reviews"
)

const (
	defaultJavReviewsLimit = 20
	maxJavReviewsLimit     = 50
)

// javReviewsHandler fetches one reviews page; tests replace it.
type javReviewsHandler func(context.Context, reviews.Request) (*reviews.Page, error)

var javReviewsService javReviewsHandler = defaultJavReviewsHandler

var (
	defaultJavReviewsOnce sync.Once
	defaultJavReviews     *reviews.Service
)

func defaultJavReviewsHandler(ctx context.Context, req reviews.Request) (*reviews.Page, error) {
	defaultJavReviewsOnce.Do(func() {
		defaultJavReviews = reviews.NewService(reviews.ServiceOptions{
			Store:    dbpkg.Default(),
			Upstream: reviews.DefaultClient(),
			Resolver: reviews.DefaultResolver(),
		})
	})
	return defaultJavReviews.Get(ctx, req)
}

// listJavReviews serves GET /jav/items/:id/reviews from JavDB's app API.
//
// Path parameter:
//   - id: local jav.id (not the JavDB movie ID)
//
// Query parameters:
//   - sort: hotly (default) or recently
//   - page: 1-based page number, default 1
//   - limit: reviews per page, default 20, range 1..50
//   - refresh: 1/true bypasses the cached page and refetches JavDB
//
// Responses are cached in the jav_review_cache table for 24 hours.
func listJavReviews(c *gin.Context) {
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id <= 0 {
		respondLocalizedError(c, http.StatusBadRequest, "JAV 作品 ID 无效", "Invalid JAV item ID")
		return
	}
	sort := strings.TrimSpace(c.Query("sort"))
	if sort == "" {
		sort = reviews.SortHotly
	}
	if sort != reviews.SortHotly && sort != reviews.SortRecently {
		respondLocalizedError(c, http.StatusBadRequest, "短评排序参数无效", "Invalid review sort parameter")
		return
	}
	page, ok := parseJavReviewsInt(c.Query("page"), 1)
	if !ok || page < 1 {
		respondLocalizedError(c, http.StatusBadRequest, "页码参数无效", "Invalid page parameter")
		return
	}
	limit, ok := parseJavReviewsInt(c.Query("limit"), defaultJavReviewsLimit)
	if !ok || limit < 1 || limit > maxJavReviewsLimit {
		respondLocalizedError(c, http.StatusBadRequest, "每页数量参数无效", "Invalid limit parameter")
		return
	}
	refresh := queryBool(c, "refresh", false)

	item, err := dbpkg.Default().GetJav(c.Request.Context(), id, nil)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			respondLocalizedError(c, http.StatusNotFound, "JAV 作品不存在", "JAV item was not found")
			return
		}
		logging.Error("get JAV item for reviews id=%d: %v", id, err)
		respondLocalizedError(c, http.StatusInternalServerError, "加载 JAV 详情失败", "Failed to load JAV details")
		return
	}
	code := strings.TrimSpace(item.Code)
	if code == "" {
		respondLocalizedError(c, http.StatusNotFound, "该条目缺少番号，无法获取 JavDB 短评", "This item has no code, so JavDB reviews are unavailable")
		return
	}
	result, err := javReviewsService(c.Request.Context(), reviews.Request{
		JavID:   item.ID,
		Code:    code,
		Sort:    sort,
		Page:    page,
		Limit:   limit,
		Refresh: refresh,
	})
	if err != nil {
		if errors.Is(err, reviews.ErrMovieNotFound) {
			respondLocalizedError(c, http.StatusNotFound, "未找到对应的 JavDB 影片", "The matching JavDB movie was not found")
			return
		}
		logging.Error("fetch JavDB reviews id=%d code=%s: %v", id, code, err)
		respondLocalizedError(c, http.StatusBadGateway, "获取 JavDB 短评失败，请稍后重试", "Failed to fetch JavDB reviews; try again later")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}

func parseJavReviewsInt(raw string, def int) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return value, true
}
