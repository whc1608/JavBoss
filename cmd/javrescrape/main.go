// Command javrescrape fills missing metadata and refreshes low-resolution
// covers for all existing JAV records. It runs as a standalone process against
// the deployed database so the running server stays responsive.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"javboss/internal/common"
	"javboss/internal/common/logging"
	dbpkg "javboss/internal/db"
	"javboss/internal/jav/rescrape"
	"javboss/internal/jav/scrape"
	"javboss/internal/util"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		if errors.Is(err, context.Canceled) {
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "javrescrape:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	baseDir := flag.String("base-dir", "", "application base directory (defaults to current directory)")
	flag.Parse()

	if *baseDir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("resolve working directory: %w", err)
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
	store := dbpkg.NewStore(database)
	dbpkg.SetDefault(store)

	runtimeCfg, err := store.ListConfig(ctx)
	if err != nil {
		return fmt.Errorf("load runtime config: %w", err)
	}
	util.SetProxySettings(runtimeCfg["proxy_mode"], runtimeCfg["proxy_host"], runtimeCfg["proxy_port"])

	// A full rescrape must hit providers rather than the 90-day lookup cache.
	scrape.SetCache(nil)
	logging.Info("javrescrape: cache disabled, baseDir=%s coverDir=%s", *baseDir, cfg.JavCoverDir)

	start := time.Now()
	stats, err := rescrape.Run(ctx, rescrape.Dependencies{
		Store:       store,
		CoverDir:    cfg.JavCoverDir,
		ResolveInfo: scrape.ResolveJavByCodes,
	}, func(done, total int) {
		if done%10 == 0 || done == total {
			logging.Info("javrescrape: progress %d/%d", done, total)
		}
	})
	if err != nil {
		return err
	}
	logging.Info("javrescrape: done in %s scanned=%d alreadyGood=%d metadataFixed=%d coversFixed=%d scrapeFailed=%d errors=%d",
		time.Since(start).Round(time.Millisecond), stats.Scanned, stats.AlreadyGood,
		stats.MetadataFixed, stats.CoversFixed, stats.ScrapeFailed, stats.Errors)
	return nil
}
