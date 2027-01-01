package db

import (
	"context"
	"errors"
	"fmt"

	"javboss/internal/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GetJavReviewCache returns the stored review page regardless of its age.
// Missing rows return nil without an error so callers can refetch.
func (store *Store) GetJavReviewCache(ctx context.Context, javID int64, sort string, page, pageSize int) (*models.JavReviewCache, error) {
	var entry models.JavReviewCache
	err := store.conn.WithContext(ctx).
		Where("jav_id = ? AND sort = ? AND page = ? AND page_size = ?", javID, sort, page, pageSize).
		Take(&entry).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get jav review cache: %w", err)
	}
	return &entry, nil
}

// SaveJavReviewCache inserts or replaces one cached review page.
func (store *Store) SaveJavReviewCache(ctx context.Context, entry *models.JavReviewCache) error {
	if entry == nil {
		return errors.New("jav review cache entry is nil")
	}
	err := store.conn.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "jav_id"}, {Name: "sort"}, {Name: "page"}, {Name: "page_size"}},
		DoUpdates: clause.AssignmentColumns([]string{"javdb_movie_id", "payload_json", "fetched_at"}),
	}).Create(entry).Error
	if err != nil {
		return fmt.Errorf("save jav review cache: %w", err)
	}
	return nil
}

// JavReviewMovieID returns the most recently stored JavDB movie ID for a JAV item.
func (store *Store) JavReviewMovieID(ctx context.Context, javID int64) (string, error) {
	var entry models.JavReviewCache
	err := store.conn.WithContext(ctx).
		Select("javdb_movie_id").
		Where("jav_id = ? AND javdb_movie_id <> ''", javID).
		Order("fetched_at DESC").
		Take(&entry).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get jav review movie id: %w", err)
	}
	return entry.JavDBMovieID, nil
}
