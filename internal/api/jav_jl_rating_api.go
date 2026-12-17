package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"javboss/internal/common/logging"
	"javboss/internal/db"
	"javboss/internal/jav/javlibrary"
)

// javJLRatingRefreshDefaultAge is how stale a stored score must be before the
// sweep looks it up again. The operator triggers a refresh weekly.
const javJLRatingRefreshDefaultAge = 7 * 24 * time.Hour

type javJLRatingRefreshState struct {
	mu         sync.Mutex
	running    bool
	startedAt  time.Time
	finishedAt time.Time
	total      int
	done       int
	rated      int
	missing    int
	failed     int
	lastError  string
}

var javJLRatingRefresh javJLRatingRefreshState

type javJLRatingRefreshPayload struct {
	Running    bool   `json:"running"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
	Total      int    `json:"total"`
	Done       int    `json:"done"`
	Rated      int    `json:"rated"`
	Missing    int    `json:"missing"`
	Failed     int    `json:"failed"`
	Error      string `json:"error,omitempty"`
}

func (s *javJLRatingRefreshState) payload() javJLRatingRefreshPayload {
	s.mu.Lock()
	defer s.mu.Unlock()
	payload := javJLRatingRefreshPayload{
		Running: s.running,
		Total:   s.total,
		Done:    s.done,
		Rated:   s.rated,
		Missing: s.missing,
		Failed:  s.failed,
		Error:   s.lastError,
	}
	if !s.startedAt.IsZero() {
		payload.StartedAt = s.startedAt.Format(time.RFC3339)
	}
	if !s.finishedAt.IsZero() {
		payload.FinishedAt = s.finishedAt.Format(time.RFC3339)
	}
	return payload
}

// startJavJLRatingRefresh kicks off a JavLibrary score sweep against the
// operator's running Edge instance. The sweep is manual by design: it needs a
// browser window whose Cloudflare challenge is already cleared.
func startJavJLRatingRefresh(c *gin.Context) {
	limit := 0
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	age := javJLRatingRefreshDefaultAge
	if raw := strings.TrimSpace(c.Query("older_than_days")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 0 {
			age = time.Duration(parsed) * 24 * time.Hour
		}
	}

	javJLRatingRefresh.mu.Lock()
	if javJLRatingRefresh.running {
		javJLRatingRefresh.mu.Unlock()
		respondLocalizedError(c, http.StatusConflict, "评分抓取正在进行中", "A JavLibrary rating refresh is already running")
		return
	}
	javJLRatingRefresh.running = true
	javJLRatingRefresh.startedAt = time.Now()
	javJLRatingRefresh.finishedAt = time.Time{}
	javJLRatingRefresh.total = 0
	javJLRatingRefresh.done = 0
	javJLRatingRefresh.rated = 0
	javJLRatingRefresh.missing = 0
	javJLRatingRefresh.failed = 0
	javJLRatingRefresh.lastError = ""
	javJLRatingRefresh.mu.Unlock()

	go runJavJLRatingRefresh(limit, age)

	c.JSON(http.StatusAccepted, javJLRatingRefresh.payload())
}

func getJavJLRatingRefresh(c *gin.Context) {
	c.JSON(http.StatusOK, javJLRatingRefresh.payload())
}

// openJavJLRatingBrowser starts the scraping browser and leaves it open on the
// JavLibrary home page so the operator can clear the Cloudflare challenge once.
// The clearance cookie stays in the dedicated profile, so later sweeps run
// without any prompt.
func openJavJLRatingBrowser(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 120*time.Second)
	defer cancel()

	browser, err := javlibrary.Attach(ctx, javlibrary.Options{OwnProfile: true, KeepTab: true}, 90*time.Second)
	if err != nil {
		logging.Error("open jl rating browser: %v", err)
		respondLocalizedError(c, http.StatusBadGateway, "启动抓取浏览器失败", "Failed to start the scraping browser")
		return
	}
	if err := browser.Navigate(ctx, javlibrary.DefaultBaseURL+"/cn/", 60*time.Second); err != nil {
		logging.Error("navigate jl browser: %v", err)
	}
	browser.Close()

	verified, note := javJLBrowserState(ctx)
	c.JSON(http.StatusOK, gin.H{"opened": true, "challenge_cleared": verified, "note": note})
}

// javJLBrowserState checks whether the dedicated profile already clears the
// Cloudflare challenge.
func javJLBrowserState(ctx context.Context) (bool, string) {
	browser, err := javlibrary.Attach(ctx, javlibrary.Options{OwnProfile: true}, 60*time.Second)
	if err != nil {
		return false, err.Error()
	}
	defer browser.Close()
	probe, err := browser.LookupOne(ctx, javlibrary.DefaultBaseURL, "SCD-248", javlibrary.SweepOptions{})
	if err != nil {
		return false, err.Error()
	}
	if probe.Code == "" {
		return false, "Cloudflare 验证未通过；请在弹出的浏览器窗口完成验证后重试"
	}
	return true, ""
}

func runJavJLRatingRefresh(limit int, age time.Duration) {
	state := &javJLRatingRefresh
	finish := func(err error) {
		state.mu.Lock()
		state.running = false
		state.finishedAt = time.Now()
		if err != nil {
			state.lastError = err.Error()
		}
		state.mu.Unlock()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()

	olderThan := time.Time{}
	if age > 0 {
		olderThan = time.Now().Add(-age)
	}
	items, err := db.Default().ListJavsForJLRating(ctx, limit, olderThan)
	if err != nil {
		logging.Error("list javs for jl rating: %v", err)
		finish(err)
		return
	}
	if len(items) == 0 {
		logging.Info("jl rating refresh: nothing to do")
		finish(nil)
		return
	}
	state.mu.Lock()
	state.total = len(items)
	state.mu.Unlock()

	// A dedicated profile avoids Edge's per-connection debug permission prompt,
	// so the sweep runs unattended. The first run needs the operator to clear the
	// Cloudflare challenge once in the visible window that this opens.
	browser, err := javlibrary.Attach(ctx, javlibrary.Options{OwnProfile: true}, 90*time.Second)
	if err != nil {
		logging.Error("jl rating refresh: %v", err)
		finish(err)
		return
	}
	defer browser.Close()

	options := javlibrary.SweepOptions{}
	codes := make([]string, 0, len(items))
	byCode := make(map[string]int64, len(items))
	for _, item := range items {
		code := strings.ToUpper(strings.TrimSpace(item.Code))
		if code == "" {
			continue
		}
		codes = append(codes, code)
		byCode[code] = item.ID
	}

	sweepErr := browser.Sweep(ctx, codes, options, func(score javlibrary.Score, lookupErr error) {
		state.mu.Lock()
		state.done++
		switch {
		case lookupErr != nil:
			state.failed++
		case !score.Found:
			// A successful visit to an unrated title still records the capture
			// time so the next weekly run skips it.
			state.missing++
		default:
			state.rated++
		}
		state.mu.Unlock()

		if lookupErr != nil || !score.Found {
			return
		}
		javID, ok := byCode[strings.ToUpper(score.Code)]
		if !ok {
			return
		}
		if err := db.Default().UpdateJavJLRating(ctx, javID, score.Score, time.Now()); err != nil {
			logging.Error("store jl rating for jav id=%d: %v", javID, err)
		}
	})
	if sweepErr != nil && !errors.Is(sweepErr, context.Canceled) {
		logging.Error("jl rating sweep: %v", sweepErr)
		finish(sweepErr)
		return
	}
	logging.Info("jl rating refresh finished: total=%d rated=%d missing=%d failed=%d", state.total, state.rated, state.missing, state.failed)
	finish(nil)
}
