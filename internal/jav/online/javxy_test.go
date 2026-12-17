package online

import (
	"testing"
)

func TestJavxyEndpointsMainFirst(t *testing.T) {
	endpoints := javxyEndpoints()
	if len(endpoints) < 2 {
		t.Fatalf("endpoints = %v, want main + worker", endpoints)
	}
	if endpoints[0] != "https://javxy.cc.cd" {
		t.Errorf("first endpoint = %q, want main site", endpoints[0])
	}
	foundWorker := false
	for _, ep := range endpoints {
		if ep == "https://worker.javxy.cc.cd" {
			foundWorker = true
		}
	}
	if !foundWorker {
		t.Error("worker endpoint missing from fallback chain")
	}
}

func TestPickJavxyStreamPrefersHighestQuality(t *testing.T) {
	payload := javxyResponse{
		Qualities: map[string]string{
			"720p":  "https://x/v720.m3u8",
			"1080p": "https://x/v1080.m3u8",
		},
		Trailer: "https://x/fallback.mp4",
	}
	if got := pickJavxyStream(payload); got != "https://x/v1080.m3u8" {
		t.Errorf("stream = %q, want 1080p", got)
	}
}

func TestValidJavxyQualitiesFiltersEmpty(t *testing.T) {
	payload := javxyResponse{Qualities: map[string]string{
		"4k":    "",
		"1080p": "https://x/1080.m3u8",
		"720p":  "javascript:void(0)",
	}}
	q := validJavxyQualities(payload)
	if len(q) != 1 || q["1080p"] != "https://x/1080.m3u8" {
		t.Errorf("qualities = %v", q)
	}
}
