package migrations

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// The jav rebuild exists to drop a foreign key, but it must not drop columns
// this repository added before it ran. Losing them silently zeroed every stored
// JavLibrary score, so the rebuild now copies whatever columns the table has.
func TestRemoveEnglishSeriesKeepsExtraJavColumns(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	setup := []string{
		`CREATE TABLE jav_studio (id integer PRIMARY KEY, name text)`,
		`CREATE TABLE jav_series (id integer PRIMARY KEY, name text, studio_id integer, is_english integer NOT NULL DEFAULT 0)`,
		`CREATE UNIQUE INDEX idx_jav_series_name_language ON jav_series(name)`,
		`CREATE TABLE jav_favorite_map (id integer PRIMARY KEY, entity_type text, entity_id integer)`,
		`CREATE TABLE jav (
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
			cover_crop_position real NOT NULL DEFAULT 1,
			rating real NOT NULL DEFAULT 0,
			jl_rating real NOT NULL DEFAULT 0,
			jl_rating_at integer NOT NULL DEFAULT 0
		)`,
		`CREATE UNIQUE INDEX idx_jav_code ON jav(code)`,
		`CREATE INDEX idx_jav_studio_id ON jav(studio_id)`,
		`CREATE INDEX idx_jav_series_id ON jav(series_id)`,
		`INSERT INTO jav (code, title, rating, jl_rating, jl_rating_at)
		 VALUES ('ABC-001', 'Kept', 4.5, 8.7, 1700000000)`,
	}
	for _, stmt := range setup {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("setup %q: %v", stmt, err)
		}
	}

	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := removeEnglishSeries(context.Background(), tx); err != nil {
		_ = tx.Rollback()
		t.Fatalf("removeEnglishSeries: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var code, title string
	var rating, jlRating float64
	var jlRatingAt int64
	if err := db.QueryRow(`SELECT code, title, rating, jl_rating, jl_rating_at FROM jav`).
		Scan(&code, &title, &rating, &jlRating, &jlRatingAt); err != nil {
		t.Fatalf("extra column missing after rebuild: %v", err)
	}
	if code != "ABC-001" || title != "Kept" || rating != 4.5 || jlRating != 8.7 || jlRatingAt != 1700000000 {
		t.Fatalf("row after rebuild = %q %q %v %v %v", code, title, rating, jlRating, jlRatingAt)
	}
}
