package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddNamedMigrationContext("202612150001_add_jav_jl_rating.go", addJavJLRating, irreversibleMigration)
}

func addJavJLRating(ctx context.Context, tx *sql.Tx) error {
	// JavLibrary scores are scraped out of band and stored separately from the
	// provider rating so both stay comparable. jl_rating_at records when the
	// score was captured, which drives the weekly refresh sweep.
	//
	// 幂等：这两列曾在旧编号 202611290001 下写入过，后来该编号被上游的
	// add_directory_cloud_scan_mode 占用，本迁移改号后会再执行一次。
	// 列已存在时跳过，避免 "duplicate column name" 让启动失败。
	for _, col := range []struct{ name, ddl string }{
		{"jl_rating", `ALTER TABLE jav ADD COLUMN jl_rating REAL NOT NULL DEFAULT 0`},
		{"jl_rating_at", `ALTER TABLE jav ADD COLUMN jl_rating_at INTEGER NOT NULL DEFAULT 0`},
	} {
		exists, err := columnExists(ctx, tx, "jav", col.name)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if err := execStatements(ctx, tx, col.ddl); err != nil {
			return err
		}
	}
	return nil
}
