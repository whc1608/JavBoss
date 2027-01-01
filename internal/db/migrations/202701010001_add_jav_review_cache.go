package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddNamedMigrationContext("202701010001_add_jav_review_cache.go", addJavReviewCache, irreversibleMigration)
}

// addJavReviewCache stores cached JavDB short review pages. Existing tables stay untouched.
func addJavReviewCache(ctx context.Context, tx *sql.Tx) error {
	return execStatements(ctx, tx,
		`CREATE TABLE jav_review_cache (
			jav_id integer,
			sort text,
			page integer,
			page_size integer,
			javdb_movie_id text NOT NULL DEFAULT "",
			payload_json text NOT NULL DEFAULT "",
			fetched_at datetime NOT NULL,
			PRIMARY KEY (jav_id, sort, page, page_size)
		)`,
	)
}
