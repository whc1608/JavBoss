package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddNamedMigrationContext("202612200001_restore_lost_jav_columns.go", restoreLostJavColumns, irreversibleMigration)
}

// javModelColumnOrder is the column order declared by models.Jav. Migrated
// schemas must match a fresh AutoMigrate, and SQLite cannot reorder columns in
// place, so the whole table is rebuilt into this shape.
var javModelColumnOrder = []string{
	"id", "code", "title", "studio_id", "series_id", "release_unix", "duration_min",
	"fetched_at", "created_at", "updated_at", "is_uncensored", "sample_images",
	"favorite_rating", "zh_title", "watched_ms", "cover_crop_position",
	"no_series", "rating", "jl_rating", "jl_rating_at",
}

// restoreLostJavColumns repairs the jav table after upstream's rebuild.
//
// 202612170001_remove_english_series 为了删掉 series_en_id 的外键重建了 jav 表。
// 它会带来两个问题：
//  1. 建表清单写死，本地在其之前追加的 rating / jl_rating / jl_rating_at 会
//     连同数据一起丢失（重建迁移已改为动态搬列，但已经跑过它的库仍需修复）。
//  2. 后加的 no_series 会排在末尾，与 models.Jav 的声明顺序不一致。
//
// 这里补齐缺失的列，并整体重建一次到模型顺序。列已存在时值原样保留。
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
	return reorderJavColumns(ctx, tx)
}

// reorderJavColumns rebuilds jav so its column order matches models.Jav.
func reorderJavColumns(ctx context.Context, tx *sql.Tx) error {
	present, err := javColumnNames(ctx, tx)
	if err != nil {
		return err
	}
	if len(present) == 0 {
		return nil
	}
	// Only reorder when every column is known; an unexpected column means the
	// schema drifted and a blind rebuild could drop data.
	known := make(map[string]bool, len(javModelColumnOrder))
	for _, name := range javModelColumnOrder {
		known[name] = true
	}
	for _, name := range present {
		if !known[name] {
			return nil
		}
	}

	columns := make([]string, 0, len(javModelColumnOrder))
	for _, name := range javModelColumnOrder {
		for _, existing := range present {
			if existing == name {
				columns = append(columns, name)
				break
			}
		}
	}
	if len(columns) == len(present) && sameColumnOrder(columns, present) {
		return nil
	}

	extra, err := collectExtraJavColumns(ctx, tx)
	if err != nil {
		return err
	}
	createNewJav := `CREATE TABLE __ordered_jav (
			id integer PRIMARY KEY AUTOINCREMENT,
			code text,
			title text,
			studio_id integer,
			series_id integer,
			release_unix integer,
			duration_min integer,
			fetched_at datetime,
			created_at datetime,
			updated_at datetime,
			is_uncensored numeric,
			sample_images text NOT NULL DEFAULT "[]",
			favorite_rating real NOT NULL DEFAULT 0,
			zh_title text NOT NULL DEFAULT "",
			watched_ms integer NOT NULL DEFAULT 0,
			cover_crop_position real NOT NULL DEFAULT 1` + extraColumnDefs(extra) + `,
			CONSTRAINT fk_jav_studio FOREIGN KEY (studio_id) REFERENCES jav_studio(id) ON UPDATE CASCADE ON DELETE SET NULL,
			CONSTRAINT fk_jav_series FOREIGN KEY (series_id) REFERENCES jav_series(id) ON UPDATE CASCADE ON DELETE SET NULL
		)`
	list := strings.Join(columns, ", ")
	return execStatements(ctx, tx,
		createNewJav,
		`INSERT INTO __ordered_jav (`+list+`) SELECT `+list+` FROM jav`,
		// Keep the AUTOINCREMENT counter; a lower seq would recycle deleted ids.
		`UPDATE sqlite_sequence SET seq = (SELECT seq FROM sqlite_sequence WHERE name = 'jav')
		 WHERE name = '__ordered_jav' AND seq < (SELECT seq FROM sqlite_sequence WHERE name = 'jav')`,
		`DROP TABLE jav`,
		`ALTER TABLE __ordered_jav RENAME TO jav`,
		`CREATE UNIQUE INDEX idx_jav_code ON jav(code)`,
		`CREATE INDEX idx_jav_studio_id ON jav(studio_id)`,
		`CREATE INDEX idx_jav_series_id ON jav(series_id)`)
}

func javColumnNames(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info('jav') ORDER BY cid`)
	if err != nil {
		return nil, fmt.Errorf("list jav columns: %w", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan jav column: %w", err)
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func sameColumnOrder(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}
