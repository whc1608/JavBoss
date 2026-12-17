package api

import "testing"

func TestNormalizeRecommendationCover(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{
			"https://c0.jdbstatic.com/thumbs/ab/ABP-123.jpg",
			"https://c0.jdbstatic.com/covers/ab/ABP-123.jpg",
		},
		{
			"https://tp.spfcas.com/abc/small_covers/ABP-123/ABP-123.jpg",
			"https://c0.jdbstatic.com/covers/ABP-123/ABP-123.jpg",
		},
		{
			"https://cdn.example.com/thumb-t.jpg",
			"https://cdn.example.com/thumb-t.jpg",
		},
	} {
		if got := normalizeRecommendationCover(tc.in); got != tc.want {
			t.Errorf("normalizeRecommendationCover(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
