package db

import (
	"context"
	"fmt"

	"javboss/internal/models"
)

// SaveJavTitleTranslation saves a separate Chinese title unless either title was edited during translation.
func (store *Store) SaveJavTitleTranslation(ctx context.Context, item *models.Jav, title string) (bool, error) {
	result := store.conn.WithContext(ctx).Model(&models.Jav{}).
		Where("id = ? AND title = ? AND zh_title = ?", item.ID, item.Title, item.ZhTitle).
		Update("zh_title", title)
	if result.Error != nil {
		return false, fmt.Errorf("save jav title translation: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}

// ListJavTitleTranslationItems includes all records, regardless of the current page or filters.
func (store *Store) ListJavTitleTranslationItems(ctx context.Context) ([]models.Jav, error) {
	var items []models.Jav
	if err := store.conn.WithContext(ctx).Select("id", "title", "zh_title").Order("id").Find(&items).Error; err != nil {
		return nil, fmt.Errorf("list jav titles for translation: %w", err)
	}
	return items, nil
}

// ListJavsForRescrape returns the metadata fields needed to decide whether a
// record is incomplete, for every JAV in the library.
// 本地新增：额外带出演员数与标签数（用子查询精确取，不整表预加载关联），
// 让缺演员/标签的作品也能被判为需要刮削。
func (store *Store) ListJavsForRescrape(ctx context.Context) ([]models.Jav, error) {
	var items []models.Jav
	if err := store.conn.WithContext(ctx).
		Select(`id, code, title, zh_title, release_unix, duration_min, studio_id, series_id,
			(SELECT COUNT(*) FROM jav_idol_map jim WHERE jim.jav_id = jav.id) AS idol_count,
			(SELECT COUNT(*) FROM jav_tag_map jtm WHERE jtm.jav_id = jav.id) AS tag_count`).
		Order("id").Find(&items).Error; err != nil {
		return nil, fmt.Errorf("list javs for rescrape: %w", err)
	}
	return items, nil
}

// GetJavTitleTranslationItem rechecks a queued title without loading its related metadata.
func (store *Store) GetJavTitleTranslationItem(ctx context.Context, id int64) (*models.Jav, error) {
	var item models.Jav
	if err := store.conn.WithContext(ctx).Select("id", "title", "zh_title").First(&item, id).Error; err != nil {
		return nil, fmt.Errorf("get jav title for translation: %w", err)
	}
	return &item, nil
}
