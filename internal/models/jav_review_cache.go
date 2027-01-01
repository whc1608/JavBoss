package models

import "time"

// JavReviewCache caches one page of JavDB short reviews for a library item.
// The primary key includes the requested page size because has_more depends on it.
type JavReviewCache struct {
	JavID        int64     `gorm:"column:jav_id;primaryKey;autoIncrement:false"`
	Sort         string    `gorm:"column:sort;primaryKey;size:16"`
	Page         int       `gorm:"column:page;primaryKey;autoIncrement:false"`
	PageSize     int       `gorm:"column:page_size;primaryKey;autoIncrement:false"`
	JavDBMovieID string    `gorm:"column:javdb_movie_id;not null;default:''"`
	PayloadJSON  string    `gorm:"column:payload_json;not null;default:''"`
	FetchedAt    time.Time `gorm:"column:fetched_at;not null"`
}
