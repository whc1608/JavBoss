// Command javjlrating fills missing JavLibrary user scores by driving the
// operator's Edge browser over the DevTools protocol.
//
// JavLibrary sits behind a Cloudflare challenge that rejects plain HTTP
// clients, so the sweep attaches to a real browser session. On the first run
// the dedicated profile needs the challenge cleared once by hand; the
// clearance cookie then persists and later runs are unattended.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"javboss/internal/common"
	"javboss/internal/common/logging"
	dbpkg "javboss/internal/db"
	"javboss/internal/jav/javlibrary"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		if errors.Is(err, context.Canceled) {
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "javjlrating:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	baseDir := flag.String("base-dir", "", "application base directory (defaults to current directory)")
	limit := flag.Int("limit", 0, "max records to look up (0 = all pending)")
	delay := flag.Duration("delay", 3*time.Second, "pause between lookups")
	dryRun := flag.Bool("dry-run", false, "only list the codes that would be looked up")
	profileDir := flag.String("profile-dir", "", "dedicated Edge profile directory (defaults to a temp profile)")
	port := flag.Int("port", 0, "DevTools port for the launched Edge (0 = pick a free port)")
	shardIndex := flag.Int("shard-index", 0, "this worker's shard index, 0-based")
	shardCount := flag.Int("shard-count", 1, "total number of parallel workers")
	flag.Parse()
	if *shardCount < 1 || *shardIndex < 0 || *shardIndex >= *shardCount {
		return fmt.Errorf("invalid shard %d/%d", *shardIndex, *shardCount)
	}

	if *baseDir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		*baseDir = cwd
	}
	cfg, err := common.LoadWithBaseDir(*baseDir)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	common.SetConfig(cfg)

	database, err := dbpkg.Open(cfg.DatabasePath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() {
		if sqlDB, dbErr := database.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	}()
	dbpkg.SetDefault(dbpkg.NewStore(database))

	// jl_rating_at = 0 means the record has never been attempted. Scores are
	// kept as-is when the title turns out to have no rating: the capture time
	// still records that we looked, so the weekly sweep can skip it.
	// Parallel workers all read the same pending list and then keep only their
	// own slice, otherwise a SQL limit would hand every worker the same rows.
	queryLimit := *limit
	if *shardCount > 1 {
		queryLimit = 0
	}
	items, err := dbpkg.Default().ListJavsForJLRating(ctx, queryLimit, time.Time{})
	if err != nil {
		return err
	}
	if len(items) == 0 {
		logging.Info("javjlrating: nothing pending")
		return nil
	}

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
	if *shardCount > 1 {
		sharded := codes[:0]
		for index, code := range codes {
			if index%*shardCount == *shardIndex {
				sharded = append(sharded, code)
			}
		}
		codes = sharded
	}
	if *limit > 0 && len(codes) > *limit {
		codes = codes[:*limit]
	}
	if len(codes) == 0 {
		logging.Info("javjlrating: no usable codes")
		return nil
	}
	logging.Info("javjlrating: %d records pending (shard %d/%d)", len(codes), *shardIndex, *shardCount)
	if *dryRun {
		for _, code := range codes {
			fmt.Println(code)
		}
		return nil
	}

	browser, err := javlibrary.Attach(ctx, javlibrary.Options{
		OwnProfile: true,
		ProfileDir: *profileDir,
		DebugPort:  *port,
	}, 90*time.Second)
	if err != nil {
		return fmt.Errorf("attach browser: %w", err)
	}
	defer browser.Close()

	var rated, missing, failed int
	options := javlibrary.SweepOptions{Delay: *delay}
	sweepErr := browser.Sweep(ctx, codes, options, func(score javlibrary.Score, lookupErr error) {
		done := rated + missing + failed + 1
		switch {
		case lookupErr != nil:
			failed++
			logging.Info("javjlrating: %d/%d %s failed: %v", done, len(codes), score.Code, lookupErr)
			return
		case !score.Found:
			missing++
			// Record the attempt so the weekly sweep does not retry endlessly.
			if id, ok := byCode[strings.ToUpper(score.Code)]; ok {
				if err := dbpkg.Default().UpdateJavJLRating(ctx, id, 0, time.Now()); err != nil {
					logging.Error("javjlrating: mark missing id=%d: %v", id, err)
				}
			}
			logging.Info("javjlrating: %d/%d %s no rating", done, len(codes), score.Code)
			return
		default:
			rated++
		}
		id, ok := byCode[strings.ToUpper(score.Code)]
		if !ok {
			return
		}
		if err := dbpkg.Default().UpdateJavJLRating(ctx, id, score.Score, time.Now()); err != nil {
			logging.Error("javjlrating: store id=%d: %v", id, err)
			return
		}
		logging.Info("javjlrating: %d/%d %s = %.2f", done, len(codes), score.Code, score.Score)
	})
	if sweepErr != nil && !errors.Is(sweepErr, context.Canceled) {
		return sweepErr
	}
	logging.Info("javjlrating: done rated=%s missing=%s failed=%s",
		strconv.Itoa(rated), strconv.Itoa(missing), strconv.Itoa(failed))
	return nil
}
