package reviews

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"javboss/internal/common/logging"
	"javboss/internal/models"
)

const (
	// SortHotly orders reviews by JavDB's hot ranking.
	SortHotly = "hotly"
	// SortRecently orders reviews by newest first.
	SortRecently = "recently"
	// SourceJavDB identifies the upstream source in API responses.
	SourceJavDB = "javdb"

	defaultSuccessTTL = 24 * time.Hour
	defaultEmptyTTL   = 10 * time.Minute
)

// CacheStore persists review pages and previously resolved JavDB movie IDs.
type CacheStore interface {
	GetJavReviewCache(ctx context.Context, javID int64, sort string, page, pageSize int) (*models.JavReviewCache, error)
	SaveJavReviewCache(ctx context.Context, entry *models.JavReviewCache) error
	JavReviewMovieID(ctx context.Context, javID int64) (string, error)
}

// Upstream fetches one page of JavDB reviews for a JavDB movie ID.
type Upstream interface {
	FetchReviews(ctx context.Context, movieID, sort string, page, limit int) ([]Review, error)
}

// Request describes one reviews page lookup.
type Request struct {
	JavID   int64
	Code    string
	Sort    string
	Page    int
	Limit   int
	Refresh bool
}

// Page is the public response served to clients.
type Page struct {
	Items   []Review `json:"items"`
	Page    int      `json:"page"`
	Limit   int      `json:"limit"`
	HasMore bool     `json:"has_more"`
	Source  string   `json:"source"`
}

// cachedPayload is the JSON stored in jav_review_cache.payload_json. Page and
// limit are part of the cache key, so only the volatile fields are persisted.
type cachedPayload struct {
	Items   []Review `json:"items"`
	HasMore bool     `json:"has_more"`
}

// ServiceOptions wires a Service. Zero TTLs select the defaults.
type ServiceOptions struct {
	Store      CacheStore
	Upstream   Upstream
	Resolver   MovieIDResolver
	Now        func() time.Time
	SuccessTTL time.Duration
	EmptyTTL   time.Duration
}

// Service caches JavDB review pages and coalesces concurrent upstream fetches.
type Service struct {
	store      CacheStore
	upstream   Upstream
	resolver   MovieIDResolver
	now        func() time.Time
	successTTL time.Duration
	emptyTTL   time.Duration
	group      singleflight.Group
}

// NewService creates a review service.
func NewService(options ServiceOptions) *Service {
	if options.Store == nil {
		panic("reviews: cache store is required")
	}
	if options.Upstream == nil {
		panic("reviews: upstream is required")
	}
	if options.Resolver == nil {
		panic("reviews: movie ID resolver is required")
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	successTTL := options.SuccessTTL
	if successTTL == 0 {
		successTTL = defaultSuccessTTL
	}
	emptyTTL := options.EmptyTTL
	if emptyTTL == 0 {
		emptyTTL = defaultEmptyTTL
	}
	return &Service{
		store:      options.Store,
		upstream:   options.Upstream,
		resolver:   options.Resolver,
		now:        now,
		successTTL: successTTL,
		emptyTTL:   emptyTTL,
	}
}

// Get returns one reviews page, serving fresh cache entries unless refresh is
// set. Upstream failures are returned without caching an empty page.
func (s *Service) Get(ctx context.Context, req Request) (*Page, error) {
	if req.Page < 1 || req.Limit < 1 {
		return nil, fmt.Errorf("javdb reviews: invalid page request page=%d limit=%d", req.Page, req.Limit)
	}
	now := s.now()
	movieID := ""
	entry, err := s.store.GetJavReviewCache(ctx, req.JavID, req.Sort, req.Page, req.Limit)
	if err != nil {
		logging.Error("javdb reviews load cache jav_id=%d sort=%s page=%d limit=%d: %v", req.JavID, req.Sort, req.Page, req.Limit, err)
		entry = nil
	}
	if entry != nil {
		movieID = strings.TrimSpace(entry.JavDBMovieID)
		if !req.Refresh {
			if payload, ok := decodeCachedPayload(entry.PayloadJSON); ok && s.fresh(entry.FetchedAt, payload, now) {
				return buildPage(req, payload), nil
			}
		}
	}
	if movieID == "" {
		movieID, err = s.movieID(ctx, req.JavID, req.Code)
		if err != nil {
			return nil, err
		}
	}
	return s.fetch(ctx, req, movieID)
}

func (s *Service) fresh(fetchedAt time.Time, payload cachedPayload, now time.Time) bool {
	ttl := s.successTTL
	if len(payload.Items) == 0 {
		ttl = s.emptyTTL
	}
	if ttl <= 0 || fetchedAt.IsZero() {
		return false
	}
	return now.Before(fetchedAt.Add(ttl))
}

func (s *Service) movieID(ctx context.Context, javID int64, code string) (string, error) {
	stored, err := s.store.JavReviewMovieID(ctx, javID)
	if err != nil {
		logging.Error("javdb reviews load movie id jav_id=%d: %v", javID, err)
	} else if movieID := strings.TrimSpace(stored); movieID != "" {
		return movieID, nil
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return "", fmt.Errorf("%w: missing JAV code", ErrMovieNotFound)
	}
	movieID, err := s.resolver.ResolveMovieID(ctx, code)
	if err != nil {
		return "", err
	}
	movieID = strings.TrimSpace(movieID)
	if movieID == "" {
		return "", fmt.Errorf("%w: code=%s", ErrMovieNotFound, code)
	}
	return movieID, nil
}

// fetchResult carries one upstream result shared by coalesced callers.
type fetchResult struct {
	payload cachedPayload
}

func (s *Service) fetch(ctx context.Context, req Request, movieID string) (*Page, error) {
	key := fmt.Sprintf("%d|%s|%d|%d|%s", req.JavID, req.Sort, req.Page, req.Limit, movieID)
	value, err, _ := s.group.Do(key, func() (any, error) {
		items, fetchErr := s.upstream.FetchReviews(ctx, movieID, req.Sort, req.Page, req.Limit)
		if fetchErr != nil {
			return nil, fetchErr
		}
		if items == nil {
			items = []Review{}
		}
		payload := cachedPayload{Items: items, HasMore: len(items) >= req.Limit}
		encoded, encodeErr := json.Marshal(payload)
		if encodeErr != nil {
			return nil, fmt.Errorf("javdb reviews encode payload: %w", encodeErr)
		}
		entry := &models.JavReviewCache{
			JavID:        req.JavID,
			Sort:         req.Sort,
			Page:         req.Page,
			PageSize:     req.Limit,
			JavDBMovieID: movieID,
			PayloadJSON:  string(encoded),
			FetchedAt:    s.now(),
		}
		if saveErr := s.store.SaveJavReviewCache(ctx, entry); saveErr != nil {
			logging.Error("javdb reviews save cache jav_id=%d sort=%s page=%d limit=%d: %v", req.JavID, req.Sort, req.Page, req.Limit, saveErr)
		}
		return &fetchResult{payload: payload}, nil
	})
	if err != nil {
		return nil, err
	}
	result, ok := value.(*fetchResult)
	if !ok || result == nil {
		return nil, errors.New("javdb reviews: empty fetch result")
	}
	return buildPage(req, result.payload), nil
}

func decodeCachedPayload(raw string) (cachedPayload, bool) {
	if strings.TrimSpace(raw) == "" {
		return cachedPayload{}, false
	}
	var payload cachedPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return cachedPayload{}, false
	}
	if payload.Items == nil {
		payload.Items = []Review{}
	}
	return payload, true
}

func buildPage(req Request, payload cachedPayload) *Page {
	items := payload.Items
	if items == nil {
		items = []Review{}
	}
	return &Page{
		Items:   items,
		Page:    req.Page,
		Limit:   req.Limit,
		HasMore: payload.HasMore,
		Source:  SourceJavDB,
	}
}
