// Command javimportrelated creates local records for the external works that
// appear in the cached online recommendations.
//
// Online recommendations come from MissAV / 123AV / Jable and are stored in
// data/cache/jav-online-related.json without a local database row. Because
// there is no row, the recommendation panel cannot show a rating for them.
// This command creates a bare record for each such code so the regular scrape
// and JavLibrary sweep can fill in metadata and scores.
//
// It never downloads video files and never overwrites an existing record.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"javboss/internal/common"
	"javboss/internal/common/logging"
	dbpkg "javboss/internal/db"
	"javboss/internal/jav/scrape"
)

type relatedItem struct {
	Code     string `json:"code"`
	Title    string `json:"title"`
	CoverURL string `json:"cover_url"`
}

type relatedEntry struct {
	Site      string        `json:"site"`
	FetchedAt string        `json:"fetched_at"`
	Items     []relatedItem `json:"items"`
}

type relatedFile struct {
	Entries   map[string]relatedEntry `json:"entries"`
	UpdatedAt string                  `json:"updated_at"`
	Site      string                  `json:"site"`
}

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "javimportrelated:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	baseDir := flag.String("base-dir", "", "application base directory (defaults to current directory)")
	cachePath := flag.String("cache", "", "path to jav-online-related.json (defaults to <base-dir>/data/cache)")
	dryRun := flag.Bool("dry-run", false, "only report what would be created")
	flag.Parse()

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

	cache := *cachePath
	if cache == "" {
		cache = filepath.Join(*baseDir, "data", "cache", "jav-online-related.json")
	}
	raw, err := os.ReadFile(cache)
	if err != nil {
		return fmt.Errorf("read related cache: %w", err)
	}
	var parsed relatedFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("decode related cache: %w", err)
	}

	// 收集去重后的番号；同一作品可能在多个源作品的推荐里重复出现。
	seen := make(map[string]relatedItem, len(parsed.Entries))
	for _, entry := range parsed.Entries {
		for _, item := range entry.Items {
			code := strings.ToUpper(strings.TrimSpace(item.Code))
			if code == "" {
				continue
			}
			if _, exists := seen[code]; exists {
				continue
			}
			item.Code = code
			seen[code] = item
		}
	}
	codes := make([]string, 0, len(seen))
	for code := range seen {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	logging.Info("javimportrelated: %d distinct codes in cache", len(codes))

	if *dryRun {
		for _, code := range codes {
			fmt.Println(code)
		}
		return nil
	}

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

	var created, existed, failed int
	for _, code := range codes {
		if err := ctx.Err(); err != nil {
			return err
		}
		existing, err := dbpkg.Default().GetJavByCode(ctx, code)
		if err != nil {
			logging.Error("javimportrelated: lookup %s: %v", code, err)
			failed++
			continue
		}
		if existing != nil {
			existed++
			continue
		}
		item := seen[code]
		title := strings.TrimSpace(item.Title)
		if title == "" {
			title = code
		}
		info := &scrape.JavInfo{
			Code:     code,
			Title:    title,
			CoverURL: strings.TrimSpace(item.CoverURL),
			Provider: scrape.ProviderJavDBAPI,
		}
		record, err := dbpkg.Default().SaveJavInfo(ctx, info)
		if err != nil {
			// 并发或唯一约束冲突时，确认记录是否已存在。
			if again, lookupErr := dbpkg.Default().GetJavByCode(ctx, code); lookupErr == nil && again != nil {
				existed++
				continue
			}
			logging.Error("javimportrelated: create %s: %v", code, err)
			failed++
			continue
		}
		created++
		if record != nil {
			logging.Info("javimportrelated: created %s id=%d", code, record.ID)
		}
	}
	logging.Info("javimportrelated: done created=%d existed=%d failed=%d", created, existed, failed)
	if failed > 0 {
		return errors.New("some records failed to import")
	}
	return nil
}
