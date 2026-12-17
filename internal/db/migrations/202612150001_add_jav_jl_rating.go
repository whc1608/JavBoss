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
	return execStatements(ctx, tx,
		`ALTER TABLE jav ADD COLUMN jl_rating REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE jav ADD COLUMN jl_rating_at INTEGER NOT NULL DEFAULT 0`,
	)
}
