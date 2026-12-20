package cover

import (
	"context"
	"sync/atomic"
	"time"
)

var active atomic.Pointer[downloader]

// Init configures downloads for scrape tasks. An empty directory disables them.
func Init(coverDir string, lookupMetadata metadataLookup) {
	active.Store(newDownloader(coverDir, lookupMetadata))
}

// RefreshLowQuality starts a background pass that re-downloads cached covers
// that are too narrow for the detail view.
// 本地新增：上游只用文件大小判断封面是否合格，历史上存下的窄封面不会自愈。
// 延迟 15 秒是为了避开启动时的目录扫描高峰。
func RefreshLowQuality(ctx context.Context) {
	manager := active.Load()
	if manager == nil {
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		manager.refreshLowQualityCovers(ctx)
	}()
}

// Exists reports whether a valid cover is cached in the configured directory.
func Exists(code string) bool {
	manager := active.Load()
	return manager != nil && exists(manager.coverDir, code)
}

// Enabled reports whether cover downloads for scrape tasks are configured.
func Enabled() bool { return active.Load() != nil }
