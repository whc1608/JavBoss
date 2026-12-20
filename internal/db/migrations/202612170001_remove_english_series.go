package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddNamedMigrationContext("202612170001_remove_english_series.go", removeEnglishSeries, irreversibleMigration)
}

// javRebuildBaseColumns lists the columns upstream knows about, in the order the
// rebuilt table declares them.
var javRebuildBaseColumns = []string{
	"id", "code", "title", "studio_id", "series_id", "release_unix", "duration_min",
	"fetched_at", "created_at", "updated_at", "is_uncensored", "sample_images",
	"favorite_rating", "zh_title", "watched_ms", "cover_crop_position",
}

func removeEnglishSeries(ctx context.Context, tx *sql.Tx) error {
	// The table-level foreign key on series_en_id requires rebuilding jav.
	//
	// 重建时必须带上表里实际存在的全部列。上游的建表清单是写死的，只覆盖到
	// 它那个版本；本仓库在它之前还追加过 rating / jl_rating / jl_rating_at，
	// 照抄清单会把这几列连同数据一起丢掉。这里动态探测额外列并一并搬运。
	extra, err := collectExtraJavColumns(ctx, tx)
	if err != nil {
		return err
	}
	createNewJav := `CREATE TABLE __new_jav (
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

	columns := strings.Join(append(append([]string{}, javRebuildBaseColumns...), extra.names...), ", ")
	return execStatements(ctx, tx,
		`DELETE FROM jav_favorite_map WHERE entity_type = 'series'
		 AND entity_id IN (SELECT id FROM jav_series WHERE is_english <> 0)`,
		`UPDATE jav SET series_id = NULL WHERE series_id IN (SELECT id FROM jav_series WHERE is_english <> 0)`,
		`DELETE FROM jav_series WHERE is_english <> 0`,
		`DROP INDEX idx_jav_series_name_language`,
		`ALTER TABLE jav_series DROP COLUMN is_english`,
		`CREATE UNIQUE INDEX idx_jav_series_name ON jav_series(name)`,
		createNewJav,
		`INSERT INTO __new_jav (`+columns+`) SELECT `+columns+` FROM jav`,
		`UPDATE sqlite_sequence SET seq = (SELECT seq FROM sqlite_sequence WHERE name = 'jav')
		 WHERE name = '__new_jav' AND seq < (SELECT seq FROM sqlite_sequence WHERE name = 'jav')`,
		`DROP TABLE jav`,
		`ALTER TABLE __new_jav RENAME TO jav`,
		`CREATE UNIQUE INDEX idx_jav_code ON jav(code)`,
		`CREATE INDEX idx_jav_studio_id ON jav(studio_id)`,
		`CREATE INDEX idx_jav_series_id ON jav(series_id)`)
}

// javRebuildTailOrder keeps locally added columns in the order the GORM model
// declares them, so the rebuilt table matches a fresh AutoMigrate schema.
var javRebuildTailOrder = []string{"no_series", "rating", "jl_rating", "jl_rating_at"}

type javColumnDef struct {
	name string
	decl string
}

type extraJavColumns struct {
	names []string
	defs  []javColumnDef
}

func extraColumnDefs(extra extraJavColumns) string {
	var builder strings.Builder
	for _, column := range extra.defs {
		builder.WriteString(",\n\t\t\t")
		builder.WriteString(column.decl)
	}
	return builder.String()
}

// collectExtraJavColumns reports the columns present in the live jav table but absent
// from the base rebuild list, along with a declaration good enough to recreate
// them. Values are copied by name; only the declaration has to be valid SQLite.
func collectExtraJavColumns(ctx context.Context, tx *sql.Tx) (extraJavColumns, error) {
	known := make(map[string]bool, len(javRebuildBaseColumns))
	for _, name := range javRebuildBaseColumns {
		known[name] = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT name, type, "notnull", dflt_value FROM pragma_table_info('jav')`)
	if err != nil {
		return extraJavColumns{}, fmt.Errorf("inspect jav columns: %w", err)
	}
	defer rows.Close()
	var extra extraJavColumns
	for rows.Next() {
		var (
			name    string
			typ     sql.NullString
			notNull sql.NullInt64
			def     sql.NullString
		)
		if err := rows.Scan(&name, &typ, &notNull, &def); err != nil {
			return extraJavColumns{}, fmt.Errorf("scan jav column: %w", err)
		}
		if known[name] {
			continue
		}
		// series_en_id 正是本迁移要删掉的外键列，不能当作额外列搬过去。
		if name == "series_en_id" {
			continue
		}
		decl := quoteIdentifier(name) + " " + normalizeColumnType(typ.String)
		if notNull.Int64 != 0 {
			decl += " NOT NULL"
		}
		if def.Valid {
			decl += " DEFAULT " + def.String
		}
		extra.names = append(extra.names, name)
		extra.defs = append(extra.defs, javColumnDef{name: name, decl: decl})
	}
	if err := rows.Err(); err != nil {
		return extraJavColumns{}, fmt.Errorf("iterate jav columns: %w", err)
	}
	extra.reorder()
	return extra, nil
}

// reorder applies javRebuildTailOrder so the rebuilt table declares the extra
// columns in model order; anything unlisted keeps its discovered position last.
func (extra *extraJavColumns) reorder() {
	rank := make(map[string]int, len(javRebuildTailOrder))
	for index, name := range javRebuildTailOrder {
		rank[name] = index
	}
	position := make(map[string]int, len(extra.names))
	for index, name := range extra.names {
		position[name] = index
	}
	order := make([]int, len(extra.names))
	for index := range order {
		order[index] = index
	}
	sort.SliceStable(order, func(a, b int) bool {
		nameA, nameB := extra.names[order[a]], extra.names[order[b]]
		rankA, okA := rank[nameA]
		rankB, okB := rank[nameB]
		switch {
		case okA && okB:
			return rankA < rankB
		case okA:
			return true
		case okB:
			return false
		default:
			return position[nameA] < position[nameB]
		}
	})
	names := make([]string, len(extra.names))
	defs := make([]javColumnDef, len(extra.defs))
	for index, source := range order {
		names[index] = extra.names[source]
		defs[index] = extra.defs[source]
	}
	extra.names = names
	extra.defs = defs
}

// normalizeColumnType preserves the declared spelling: SQLite stores column
// types verbatim, and the schema comparison expects migrated types to match a
// fresh AutoMigrate (which writes them lower-case).
func normalizeColumnType(typ string) string {
	typ = strings.TrimSpace(typ)
	if typ == "" {
		return "text"
	}
	return typ
}
