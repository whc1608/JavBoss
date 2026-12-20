package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddNamedMigrationContext("202612200001_restore_lost_jav_columns.go", restoreLostJavColumns, irreversibleMigration)
}

// restoreLostJavColumns puts back columns that upstream's jav table rebuild drops.
//
// 202612170001_remove_english_series 为了删掉 series_en_id 的外键重建了 jav 表，
// 但建表语句里的列清单是写死的，只覆盖到它自己那个版本为止。本地在它之前
// 追加的 rating / jl_rating / jl_rating_at 因此在重建后消失，写入直接报
// "table jav has no column named rating"。
//
// 已经跑过重建的库需要补列；老库若本来就有这些列则跳过。
func restoreLostJavColumns(ctx context.Context, tx *sql.Tx) error {
	for _, col := range []struct{ name, ddl string }{
		{"rating", `ALTER TABLE jav ADD COLUMN rating REAL NOT NULL DEFAULT 0`},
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
