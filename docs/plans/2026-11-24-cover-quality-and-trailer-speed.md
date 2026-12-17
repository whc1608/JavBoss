# 封面清晰度与预告片加载速度优化实施计划

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** 让详情页封面优先使用站点大图并自动重刷历史低清封面；让预告片在详情页打开时预解析、点击即播，并减少串行等待。

**Architecture:** 后端在封面 URL 归一化阶段把 JavDB `small_covers`/`thumbs` 升级为 `covers`、JavLibrary `ps.jpg` 升级为 `pl.jpg`，下载阶段优先选择宽度达标的 provider，启动后后台扫描 `data/cover` 重刷低清文件。前端新增解析结果缓存、详情页预解析、多源并行选择与失败源短期记忆，后端代理视频流留到第二阶段。

**Tech Stack:** Go 1.25 + GORM/Gin（后端），React 18 + Vite + Tailwind + hls.js/video.js（前端），Node 内置 `node --test`。

---

## 范围与约束

- 不接入 DMM 或任何第三方封面/中转服务，只使用现有 provider 的大图规则。
- 不修改 README、不修改既有数据库迁移。
- 后端媒体代理（Range/HLS 重写）本阶段不做，只在计划末尾记录后续入口。
- 参考脚本为 GPL-3.0，本项目 `LICENSE` 同为 GPL-3.0，规则可借鉴；实现需独立编写。
- 现有封面宽度分布：313 张中 301 张 800–999px（最大 840）、9 张 <600px（其中 5 张 160×108）、3 张 600–799px。重刷阈值取 800px。

---

## Part A：封面清晰度

### Task 1：升级封面 URL 归一化规则

**Files:**
- Modify: `internal/jav/scrape/cover/normalize.go`
- Test: `internal/jav/scrape/cover/normalize_test.go`

**Step 1: 更新测试为期望的大图地址**

把 `normalize_test.go` 的用例改成：

```go
func TestNormalizeCoverURL(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{
			"https://tp.spfcas.com/abc/small_covers/ABP-123/ABP-123.jpg",
			"https://c0.jdbstatic.com/covers/ABP-123/ABP-123.jpg",
		},
		{
			"https://tp.spfcas.com/rhe951l4q/covers/ABP/ABP-123.jpg",
			"https://c0.jdbstatic.com/covers/ABP/ABP-123.jpg",
		},
		{
			"https://c0.jdbstatic.com/thumbs/ab/ABP-123.jpg",
			"https://c0.jdbstatic.com/covers/ab/ABP-123.jpg",
		},
		{
			"https://pics.dmm.co.jp/mono/movie/adult/abp123/abp123ps.jpg",
			"https://pics.dmm.co.jp/mono/movie/adult/abp123/abp123pl.jpg",
		},
	} {
		if got := NormalizeCoverURL(tc.in); got != tc.want {
			t.Errorf("NormalizeCoverURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeCoverURLLeavesOthersAlone(t *testing.T) {
	for _, in := range []string{
		"",
		"https://www.javbus.com/pics/cover/brt2_b.jpg",
		"https://example.com/covers/ABP-123.jpg",
		"not a url",
	} {
		if got := NormalizeCoverURL(in); got != in {
			t.Errorf("NormalizeCoverURL(%q) = %q, want unchanged", in, got)
		}
	}
}
```

**Step 2: 运行测试确认失败**

```powershell
cd f:\myWorkspace\TraeProjects\JavBoss
$env:GOCACHE = "f:\myWorkspace\TraeProjects\JavBoss\.gocache"
go test ./internal/jav/scrape/cover/ -run TestNormalizeCoverURL -v
```

Expected: FAIL，`small_covers`/`thumbs`/`ps.jpg` 用例不匹配。

**Step 3: 实现升级规则**

`normalize.go` 改为：

```go
var jdbImagePath = regexp.MustCompile(`^/(?:rhe951l4q/)?(?:[^/]+/)?(covers|small_covers|thumbs)/([^/]+)/([^/]+)\.jpg$`)

// NormalizeCoverURL rewrites known JavDB image hosts to the watermark-free
// static CDN and upgrades thumbnail paths to the full-size cover:
//
//	tp.spfcas.com/<id>/small_covers/... → c0.jdbstatic.com/covers/...
//	c0.jdbstatic.com/thumbs/...         → c0.jdbstatic.com/covers/...
//
// It also upgrades DMM/JavLibrary style `ps.jpg` posters to `pl.jpg`.
func NormalizeCoverURL(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" {
		return value
	}
	upgradePosterSuffix(u)
	host := strings.ToLower(u.Hostname())
	if host != "tp.spfcas.com" && host != "c0.jdbstatic.com" {
		return u.String()
	}
	match := jdbImagePath.FindStringSubmatch(u.Path)
	if match == nil {
		return u.String()
	}
	u.Scheme = "https"
	u.Host = "c0.jdbstatic.com"
	u.Path = "/covers/" + url.PathEscape(match[2]) + "/" + url.PathEscape(match[3]) + ".jpg"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func upgradePosterSuffix(u *url.URL) {
	lower := strings.ToLower(u.Path)
	if !strings.HasSuffix(lower, "ps.jpg") {
		return
	}
	u.Path = u.Path[:len(u.Path)-len("ps.jpg")] + "pl.jpg"
}
```

注意：`upgradePosterSuffix` 修改后，非 JavDB host 分支返回 `u.String()` 而不是原始 `value`，以保证 `ps→pl` 生效；空值/解析失败仍返回 `value`。

**Step 4: 运行测试确认通过**

```powershell
go test ./internal/jav/scrape/cover/ -run TestNormalizeCoverURL -v
```

Expected: PASS。

**Step 5: 提交**

```powershell
git add internal/jav/scrape/cover/normalize.go internal/jav/scrape/cover/normalize_test.go
git commit -m "feat(cover): upgrade JavDB thumbnails and DMM ps posters to full-size images"
```

---

### Task 2：下载时优先选择宽度达标的 provider

**Files:**
- Modify: `internal/jav/scrape/cover/queue.go:36-40,159-288`
- Test: `internal/jav/scrape/cover/queue_test.go`

**Step 1: 新增失败测试**

在 `queue_test.go` 末尾追加：

```go
func TestDownloadCoverFromProvidersPrefersWideCover(t *testing.T) {
	wide := encodeTestCover(t, 1200, 800)
	narrow := encodeTestCover(t, 600, 400)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		if r.URL.Path == "/wide.jpg" {
			_, _ = w.Write(wide)
			return
		}
		_, _ = w.Write(narrow)
	}))
	defer server.Close()

	originalLookup := lookupJavByCode
	t.Cleanup(func() { lookupJavByCode = originalLookup })
	lookupJavByCode = func(_ context.Context, code string, provider scrape.Provider) (*scrape.JavInfo, error) {
		switch provider {
		case scrape.ProviderJavBus:
			return &scrape.JavInfo{CoverURL: server.URL + "/narrow.jpg"}, nil
		case scrape.ProviderJavDatabase:
			return &scrape.JavInfo{CoverURL: server.URL + "/wide.jpg"}, nil
		default:
			return nil, scrape.ErrNotFound
		}
	}

	coverDir := t.TempDir()
	providers := []scrape.Provider{scrape.ProviderJavBus, scrape.ProviderJavDatabase}
	if err := downloadCoverFromProviders(context.Background(), coverDir, providers, "ABC-001"); err != nil {
		t.Fatal(err)
	}
	path, ok := FindPath(coverDir, "ABC-001")
	if !ok {
		t.Fatal("cover not found")
	}
	width, ok := coverImageWidth(path)
	if !ok || width != 1200 {
		t.Fatalf("cover width = %d (ok=%t), want 1200", width, ok)
	}
}

func encodeTestCover(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
```

**Step 2: 运行测试确认失败**

```powershell
go test ./internal/jav/scrape/cover/ -run TestDownloadCoverFromProvidersPrefersWideCover -v
```

Expected: FAIL，最终宽度为 600。

**Step 3: 拆分“下载到临时文件”和“提交”**

在 `queue.go` 中新增常量与类型：

```go
const (
	minValidCoverSizeBytes int64 = 5 * 1024
	minValidCoverWidth           = 480
	// Most providers cap covers at ~840px, so this must stay at the same level
	// as the refresh threshold to keep the early exit effective.
	minPreferredCoverWidth = 800
	minRefreshCoverWidth   = 800
	coverProviderTimeout   = 8 * time.Second
)

type fetchedCover struct {
	dir      string
	code     string
	ext      string
	width    int
	hasWidth bool
	done     bool
}

func (f *fetchedCover) tmpPath() string {
	return filepath.Join(f.dir, f.code+f.ext) + ".tmp"
}

func (f *fetchedCover) discard() {
	if f == nil || f.done {
		return
	}
	_ = os.Remove(f.tmpPath())
	f.done = true
}

func (f *fetchedCover) commit() error {
	if f == nil {
		return errors.New("nil cover")
	}
	target := filepath.Join(f.dir, f.code+f.ext)
	removeCoverFiles(f.dir, f.code)
	if err := os.Rename(f.tmpPath(), target); err != nil {
		_ = os.Remove(f.tmpPath())
		return fmt.Errorf("finalize cover: %w", err)
	}
	f.done = true
	return nil
}
```

把现有 `downloadCover` 的主体改成 `fetchCover`，返回 `*fetchedCover`：

```go
func fetchCover(ctx context.Context, coverDir, code, coverURL string, enforceMinWidth bool) (*fetchedCover, error) {
	code = normalizeCode(code)
	if code == "" {
		return nil, errors.New("empty code")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, coverURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build cover request: %w", err)
	}
	setCoverDownloadHeaders(req)
	resp, err := util.DefaultCachedHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("download cover: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound {
			return nil, errCoverNotFound
		}
		return nil, fmt.Errorf("download cover: status %s", resp.Status)
	}

	ext := strings.ToLower(path.Ext(resp.Request.URL.Path))
	if ext == "" || len(ext) > 5 {
		ext = guessExt(resp.Header.Get("Content-Type"))
	}
	if ext == "" {
		ext = ".jpg"
	}

	fetched := &fetchedCover{dir: coverDir, code: code, ext: ext}
	if err := os.MkdirAll(filepath.Dir(fetched.tmpPath()), 0o755); err != nil {
		return nil, fmt.Errorf("ensure cover dir: %w", err)
	}
	out, err := os.Create(fetched.tmpPath())
	if err != nil {
		return nil, fmt.Errorf("create temp: %w", err)
	}
	body, encoded := javdb.DecodeImageBody(resp.Body)
	written, err := io.Copy(out, body)
	if err != nil {
		out.Close()
		fetched.discard()
		return nil, fmt.Errorf("write cover: %w", err)
	}
	if err := out.Close(); err != nil {
		fetched.discard()
		return nil, fmt.Errorf("close cover: %w", err)
	}
	if written < minValidCoverSizeBytes {
		fetched.discard()
		return nil, fmt.Errorf("%w: size %d below minimum %d", errInvalidCover, written, minValidCoverSizeBytes)
	}
	blacklisted, err := isBlacklistedCoverFile(fetched.tmpPath(), written)
	if err != nil {
		fetched.discard()
		return nil, fmt.Errorf("check cover blacklist: %w", err)
	}
	if blacklisted {
		fetched.discard()
		return nil, fmt.Errorf("%w: known placeholder image", errInvalidCover)
	}
	if encoded && !isDecodableCoverFile(fetched.tmpPath()) {
		fetched.discard()
		return nil, fmt.Errorf("%w: file (%d bytes) is not a decodable image", errInvalidCover, written)
	}
	if width, ok := coverImageWidth(fetched.tmpPath()); ok {
		fetched.width, fetched.hasWidth = width, true
		if enforceMinWidth && width < minValidCoverWidth {
			fetched.discard()
			return nil, fmt.Errorf("%w: width %d below minimum %d (likely a thumbnail)", errInvalidCover, width, minValidCoverWidth)
		}
	}
	return fetched, nil
}

func downloadCover(ctx context.Context, coverDir, code, coverURL string, enforceMinWidth bool) error {
	fetched, err := fetchCover(ctx, coverDir, code, coverURL, enforceMinWidth)
	if err != nil {
		return err
	}
	return fetched.commit()
}
```

把 `downloadCoverFromProviders` 改为返回最佳结果：

```go
func fetchCoverFromProviders(ctx context.Context, coverDir string, providers []scrape.Provider, code string) (*fetchedCover, error) {
	var lastErr error
	var best *fetchedCover
	for _, provider := range providers {
		if err := ctx.Err(); err != nil {
			best.discard()
			return nil, err
		}
		providerCtx, cancel := context.WithTimeout(ctx, coverProviderTimeout)
		info, err := lookupJavByCode(providerCtx, code, provider)
		if err != nil {
			cancel()
			if errors.Is(err, scrape.ErrNotFound) {
				continue
			}
			lastErr = err
			logging.Error("fetch cover metadata failed: provider=%s code=%s err=%v", provider.String(), code, err)
			continue
		}

		coverURL := ""
		if info != nil {
			coverURL = strings.TrimSpace(info.CoverURL)
		}
		if coverURL == "" {
			cancel()
			continue
		}
		fetched, err := fetchCover(providerCtx, coverDir, code, NormalizeCoverURL(coverURL), true)
		cancel()
		if err != nil {
			if errors.Is(err, errCoverNotFound) || errors.Is(err, errInvalidCover) {
				lastErr = err
				continue
			}
			lastErr = err
			logging.Error("download cover failed: provider=%s code=%s err=%v", provider.String(), code, err)
			continue
		}
		if !fetched.hasWidth || fetched.width >= minPreferredCoverWidth {
			best.discard()
			return fetched, nil
		}
		if best == nil || fetched.width > best.width {
			best.discard()
			best = fetched
		} else {
			fetched.discard()
		}
	}
	if err := ctx.Err(); err != nil {
		best.discard()
		return nil, err
	}
	if best != nil {
		return best, nil
	}
	if lastErr != nil {
		return nil, fmt.Errorf("download cover from providers: %w", lastErr)
	}
	return nil, errCoverNotFound
}

func downloadCoverFromProviders(ctx context.Context, coverDir string, providers []scrape.Provider, code string) error {
	fetched, err := fetchCoverFromProviders(ctx, coverDir, providers, code)
	if err != nil {
		return err
	}
	return fetched.commit()
}
```

**Step 4: 运行覆盖测试**

```powershell
go test ./internal/jav/scrape/cover/ -v
```

Expected: 全部 PASS。

**Step 5: 提交**

```powershell
git add internal/jav/scrape/cover/queue.go internal/jav/scrape/cover/queue_test.go
git commit -m "feat(cover): prefer full-size provider images and keep the widest fallback"
```

---

### Task 3：推荐封面落盘也走大图规则

**Files:**
- Modify: `internal/api/jav_cover_api.go:35-45`
- Test: `internal/api/jav_api_test.go`（已有用例，补断言）

**Step 1: 修改落盘函数**

```go
func downloadJavCoverFromURL(ctx context.Context, code, coverURL string) {
	cfg := common.CurrentConfig()
	if cfg == nil {
		return
	}
	coverURL = cover.NormalizeCoverURL(coverURL)
	if coverURL == "" {
		return
	}
	downloadCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = cover.DownloadFromURL(downloadCtx, cfg.JavCoverDir, code, coverURL)
}
```

**Step 2: 补测试**

`downloadJavCoverFromURL` 依赖全局配置和网络，直接单测成本高。把归一化抽成可测的纯函数：

```go
func normalizeRecommendationCover(raw string) string {
	return cover.NormalizeCoverURL(raw)
}
```

`downloadJavCoverFromURL` 内改用 `normalizeRecommendationCover(coverURL)`。

在 `internal/api/jav_cover_api_test.go`（新建）中测试：

```go
func TestNormalizeRecommendationCover(t *testing.T) {
	got := normalizeRecommendationCover("https://c0.jdbstatic.com/thumbs/ab/ABP-123.jpg")
	want := "https://c0.jdbstatic.com/covers/ab/ABP-123.jpg"
	if got != want {
		t.Fatalf("normalizeRecommendationCover = %q, want %q", got, want)
	}
}
```

现有 `internal/api/jav_api_test.go` 中注入假 `downloadCover` 的用例不受影响，因为归一化只发生在真实实现里。

**Step 3: 运行测试**

```powershell
go test ./internal/api/... ./internal/jav/scrape/cover/... -run "Cover|Jav" -v
```

Expected: PASS。

**Step 4: 提交**

```powershell
git add internal/api/jav_cover_api.go internal/api/jav_api_test.go
git commit -m "feat(cover): normalize recommendation cover URLs before caching"
```

---

### Task 4：启动后后台重刷低清封面

**Files:**
- Modify: `internal/jav/scrape/cover/queue.go`
- Modify: `internal/jav/scrape/cover/runtime.go`
- Test: `internal/jav/scrape/cover/queue_test.go`

**Step 1: 新增失败测试**

```go
func TestRefreshCoverReplacesNarrowFile(t *testing.T) {
	narrow := encodeTestCover(t, 400, 300)
	wide := encodeTestCover(t, 1200, 800)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(wide)
	}))
	defer server.Close()

	coverDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(coverDir, "abc-001.jpg"), narrow, 0o644); err != nil {
		t.Fatal(err)
	}

	originalLookup := lookupJavByCode
	t.Cleanup(func() { lookupJavByCode = originalLookup })
	lookupJavByCode = func(_ context.Context, code string, provider scrape.Provider) (*scrape.JavInfo, error) {
		return &scrape.JavInfo{CoverURL: server.URL + "/wide.jpg"}, nil
	}

	providers := []scrape.Provider{scrape.ProviderJavBus}
	if err := handleTaskWithOptions(context.Background(), coverDir, providers, "ABC-001", true); err != nil {
		t.Fatal(err)
	}
	path, _ := FindPath(coverDir, "ABC-001")
	if width, ok := coverImageWidth(path); !ok || width != 1200 {
		t.Fatalf("refreshed width = %d (ok=%t), want 1200", width, ok)
	}
}

func TestRefreshCoverKeepsWiderExistingFile(t *testing.T) {
	wide := encodeTestCover(t, 1200, 800)
	narrow := encodeTestCover(t, 400, 300)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(narrow)
	}))
	defer server.Close()

	coverDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(coverDir, "abc-001.jpg"), wide, 0o644); err != nil {
		t.Fatal(err)
	}
	originalLookup := lookupJavByCode
	t.Cleanup(func() { lookupJavByCode = originalLookup })
	lookupJavByCode = func(_ context.Context, code string, provider scrape.Provider) (*scrape.JavInfo, error) {
		return &scrape.JavInfo{CoverURL: server.URL + "/narrow.jpg"}, nil
	}

	providers := []scrape.Provider{scrape.ProviderJavBus}
	if err := handleTaskWithOptions(context.Background(), coverDir, providers, "ABC-001", true); err != nil {
		t.Fatal(err)
	}
	path, _ := FindPath(coverDir, "ABC-001")
	if width, ok := coverImageWidth(path); !ok || width != 1200 {
		t.Fatalf("existing width = %d (ok=%t), want 1200", width, ok)
	}
}
```

**Step 2: 运行确认失败**

```powershell
go test ./internal/jav/scrape/cover/ -run TestRefreshCover -v
```

Expected: FAIL，`handleTaskWithOptions` 未定义。

**Step 3: 实现 force 任务与目录扫描**

`queue.go` 的 `queue` 结构体增加：

```go
forceTasks     chan string
```

`newQueue` 初始化：

```go
forceTasks: make(chan string, 1024),
```

`worker` 增加分支：

```go
case code := <-m.forceTasks:
	func() {
		defer m.clearScheduled(code)
		if err := handleTaskWithOptions(ctx, m.coverDir, m.providers, code, true); err != nil {
			logging.Error("jav cover refresh: code=%s err=%v", code, err)
		}
	}()
```

保留 `handleTask` 四参数签名：

```go
func handleTask(ctx context.Context, coverDir string, providers []scrape.Provider, code string) error {
	return handleTaskWithOptions(ctx, coverDir, providers, code, false)
}

func handleTaskWithOptions(ctx context.Context, coverDir string, providers []scrape.Provider, code string, force bool) error {
	code = normalizeCode(code)
	if code == "" {
		return errors.New("empty code")
	}
	if !force && exists(coverDir, code) {
		return nil
	}
	if !force {
		return downloadCoverFromProviders(ctx, coverDir, providers, code)
	}

	oldPath, oldExists := FindPath(coverDir, code)
	oldWidth, oldHasWidth := 0, false
	if oldExists {
		oldWidth, oldHasWidth = coverImageWidth(oldPath)
	}
	fetched, err := fetchCoverFromProviders(ctx, coverDir, providers, code)
	if err != nil {
		return err
	}
	if oldExists && oldHasWidth && fetched.hasWidth && fetched.width < oldWidth {
		fetched.discard()
		return nil
	}
	return fetched.commit()
}

func (m *queue) enqueueForce(code string) {
	if m == nil {
		return
	}
	code = normalizeCode(code)
	if code == "" {
		return
	}
	m.mu.Lock()
	if m.scheduled == nil {
		m.scheduled = make(map[string]struct{})
	}
	if _, ok := m.scheduled[code]; ok {
		m.mu.Unlock()
		return
	}
	m.scheduled[code] = struct{}{}
	m.mu.Unlock()
	m.forceTasks <- code
}

func (m *queue) refreshLowQualityCovers(ctx context.Context) {
	if m == nil {
		return
	}
	entries, err := os.ReadDir(m.coverDir)
	if err != nil {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if !slices.Contains(knownExts, ext) {
			continue
		}
		width, ok := coverImageWidth(filepath.Join(m.coverDir, entry.Name()))
		if ok && width >= minRefreshCoverWidth {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		m.enqueueForce(strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())))
	}
}
```

`queue.go` 需要新增 import：`slices`、`time` 已有。

`runtime.go` 的 `Start` 增加延迟扫描：

```go
func Start(ctx context.Context, coverDir string) {
	q := newQueue(coverDir)
	active.Store(q)
	q.Start(ctx)
	if q == nil {
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		q.refreshLowQualityCovers(ctx)
	}()
}
```

`runtime.go` 增加 import `time`。

**Step 4: 运行全部封面测试**

```powershell
go test ./internal/jav/scrape/cover/... -v
```

Expected: PASS。

**Step 5: 提交**

```powershell
git add internal/jav/scrape/cover/queue.go internal/jav/scrape/cover/runtime.go internal/jav/scrape/cover/queue_test.go
git commit -m "feat(cover): refresh low-resolution covers in the background at startup"
```

---

## Part B：预告片前端提速

### Task 5：新增解析缓存与失败记忆模块

**Files:**
- Create: `web/src/features/playback/trailerSourceCache.js`
- Test: `web/tests/features/playback/trailerSourceCache.test.js`

**Step 1: 写测试**

```js
import test from 'node:test'
import assert from 'node:assert/strict'
import {
  clearTrailerSourceCache,
  getCachedTrailerSource,
  isTrailerSourceFailed,
  markTrailerSourceFailed,
  setCachedTrailerSource,
} from '../../../src/features/playback/trailerSourceCache.js'

class MemoryStorage {
  constructor() {
    this.map = new Map()
  }
  getItem(key) {
    return this.map.has(key) ? this.map.get(key) : null
  }
  setItem(key, value) {
    this.map.set(key, String(value))
  }
  removeItem(key) {
    this.map.delete(key)
  }
}

test('caches and returns a trailer source', () => {
  globalThis.sessionStorage = new MemoryStorage()
  setCachedTrailerSource('abp-123:1', { kind: 'trailer', stream_url: 'https://x/t.m3u8' })
  assert.equal(getCachedTrailerSource('abp-123:1')?.stream_url, 'https://x/t.m3u8')
})

test('expires cached sources', () => {
  globalThis.sessionStorage = new MemoryStorage()
  setCachedTrailerSource('abp-123:1', { kind: 'trailer', stream_url: 'x' }, 0)
  assert.equal(getCachedTrailerSource('abp-123:1'), null)
})

test('remembers failed sources for a short window', () => {
  globalThis.sessionStorage = new MemoryStorage()
  markTrailerSourceFailed('abp-123:1', 'bridge', 0)
  assert.equal(isTrailerSourceFailed('abp-123:1', 'bridge'), false)
  markTrailerSourceFailed('abp-123:1', 'bridge')
  assert.equal(isTrailerSourceFailed('abp-123:1', 'bridge'), true)
  clearTrailerSourceCache('abp-123:1')
  assert.equal(isTrailerSourceFailed('abp-123:1', 'bridge'), false)
})
```

**Step 2: 运行确认失败**

```powershell
cd f:\myWorkspace\TraeProjects\JavBoss\web
node --test tests/features/playback/trailerSourceCache.test.js
```

Expected: FAIL，模块不存在。

**Step 3: 实现模块**

```js
const SOURCE_TTL_MS = 2 * 60 * 1000
const FAIL_TTL_MS = 5 * 60 * 1000
const SOURCE_PREFIX = 'javboss_trailer_source_v1_'
const FAIL_PREFIX = 'javboss_trailer_fail_v1_'

const memorySources = new Map()

function storage() {
  try {
    return typeof sessionStorage === 'undefined' ? null : sessionStorage
  } catch {
    return null
  }
}

function readJSON(key) {
  const store = storage()
  const raw = store ? store.getItem(key) : memorySources.get(key)
  if (!raw) return null
  try {
    return JSON.parse(raw)
  } catch {
    return null
  }
}

function writeJSON(key, value) {
  const raw = JSON.stringify(value)
  const store = storage()
  if (store) store.setItem(key, raw)
  else memorySources.set(key, raw)
}

function removeKey(key) {
  const store = storage()
  if (store) store.removeItem(key)
  else memorySources.delete(key)
}

export function getCachedTrailerSource(cacheKey) {
  const entry = readJSON(SOURCE_PREFIX + cacheKey)
  if (!entry?.source) return null
  if (Date.now() - Number(entry.at || 0) > SOURCE_TTL_MS) {
    removeKey(SOURCE_PREFIX + cacheKey)
    return null
  }
  return entry.source
}

export function setCachedTrailerSource(cacheKey, source, ttlMs = SOURCE_TTL_MS) {
  if (!cacheKey || !source) return
  writeJSON(SOURCE_PREFIX + cacheKey, { source, at: Date.now(), ttlMs })
}

export function markTrailerSourceFailed(cacheKey, sourceKey, ttlMs = FAIL_TTL_MS) {
  if (!cacheKey || !sourceKey) return
  writeJSON(FAIL_PREFIX + cacheKey, { sourceKey, at: Date.now(), ttlMs })
}

export function isTrailerSourceFailed(cacheKey, sourceKey) {
  const entry = readJSON(FAIL_PREFIX + cacheKey)
  if (!entry || entry.sourceKey !== sourceKey) return false
  const ttl = Number(entry.ttlMs || FAIL_TTL_MS)
  if (Date.now() - Number(entry.at || 0) > ttl) {
    removeKey(FAIL_PREFIX + cacheKey)
    return false
  }
  return true
}

export function clearTrailerSourceCache(cacheKey) {
  removeKey(SOURCE_PREFIX + cacheKey)
  removeKey(FAIL_PREFIX + cacheKey)
}
```

注意：`ttlMs` 需要参与过期计算。`getCachedTrailerSource` 读 `entry.ttlMs`：

```js
const ttl = Number(entry.ttlMs || SOURCE_TTL_MS)
if (Date.now() - Number(entry.at || 0) > ttl) { ... }
```

**Step 4: 运行测试**

```powershell
node --test tests/features/playback/trailerSourceCache.test.js
```

Expected: PASS。

**Step 5: 提交**

```powershell
git add web/src/features/playback/trailerSourceCache.js web/tests/features/playback/trailerSourceCache.test.js
git commit -m "feat(trailer): cache resolved sources and remember failed providers"
```

---

### Task 6：实现多源并行选择器

**Files:**
- Create: `web/src/features/playback/onlineSourceSelection.js`
- Test: `web/tests/features/playback/onlineSourceSelection.test.js`

**Step 1: 写测试**

```js
import test from 'node:test'
import assert from 'node:assert/strict'
import {
  isPlayableOnlineSource,
  isTrailerOnlineSource,
  selectOnlineSource,
} from '../../../src/features/playback/onlineSourceSelection.js'

test('returns the first trailer immediately', async () => {
  const result = await selectOnlineSource([
    { key: 'backend', promise: Promise.resolve({ kind: 'trailer', stream_url: 't' }) },
    { key: 'bridge', promise: new Promise(() => {}) },
  ])
  assert.equal(result.key, 'backend')
})

test('prefers a slower trailer within the grace window', async () => {
  const result = await selectOnlineSource(
    [
      { key: 'bridge', promise: Promise.resolve({ kind: 'stream', stream_url: 's' }) },
      {
        key: 'backend',
        promise: new Promise((resolve) => setTimeout(() => resolve({ kind: 'trailer', stream_url: 't' }), 30)),
      },
    ],
    { preferTrailer: true, graceMs: 200 }
  )
  assert.equal(result.key, 'backend')
})

test('falls back to a playable stream when the trailer misses the window', async () => {
  const result = await selectOnlineSource(
    [
      { key: 'bridge', promise: Promise.resolve({ kind: 'stream', stream_url: 's' }) },
      { key: 'backend', promise: new Promise(() => {}) },
    ],
    { preferTrailer: true, graceMs: 20 }
  )
  assert.equal(result.key, 'bridge')
})

test('rejects when every source fails', async () => {
  await assert.rejects(
    selectOnlineSource([
      { key: 'bridge', promise: Promise.reject(new Error('boom')) },
      { key: 'backend', promise: Promise.reject(new Error('down')) },
    ])
  )
})

test('recognizes playable and trailer sources', () => {
  assert.equal(isPlayableOnlineSource({ stream_url: 'x' }), true)
  assert.equal(isPlayableOnlineSource({ iframe_url: 'x' }), true)
  assert.equal(isPlayableOnlineSource({}), false)
  assert.equal(isTrailerOnlineSource({ kind: 'Trailer' }), true)
  assert.equal(isTrailerOnlineSource({ kind: 'stream' }), false)
})
```

**Step 2: 运行确认失败**

```powershell
node --test tests/features/playback/onlineSourceSelection.test.js
```

**Step 3: 实现**

```js
export function isPlayableOnlineSource(source) {
  return Boolean(source && (source.stream_url || source.iframe_url))
}

export function isTrailerOnlineSource(source) {
  return String(source?.kind || '').toLowerCase() === 'trailer'
}

export function selectOnlineSource(tasks, { preferTrailer = false, graceMs = 2500 } = {}) {
  const list = (Array.isArray(tasks) ? tasks : []).filter((task) => task?.promise)
  if (!list.length) {
    return Promise.reject(new Error('no online source task'))
  }
  return new Promise((resolve, reject) => {
    let settled = 0
    let winner = null
    let trailer = null
    let lastError = null
    let graceTimer = null
    let done = false

    const cleanup = () => {
      if (graceTimer) {
        clearTimeout(graceTimer)
        graceTimer = null
      }
    }
    const finish = (entry) => {
      if (done) return
      done = true
      cleanup()
      resolve(entry)
    }
    const fail = (error) => {
      if (done) return
      done = true
      cleanup()
      reject(error)
    }
    const settle = () => {
      settled += 1
      if (settled < list.length) return
      if (trailer) finish(trailer)
      else if (winner) finish(winner)
      else fail(lastError || new Error('no online source'))
    }

    list.forEach((task) => {
      Promise.resolve(task.promise)
        .then((source) => {
          if (done) return
          const entry = { source, key: task.key }
          if (isPlayableOnlineSource(source)) {
            if (preferTrailer && isTrailerOnlineSource(source)) {
              trailer = entry
              finish(entry)
              return
            }
            if (!winner) {
              winner = entry
              if (!preferTrailer) {
                finish(entry)
                return
              }
              if (graceMs > 0) {
                graceTimer = setTimeout(() => {
                  graceTimer = null
                  if (!done && !trailer && winner) finish(winner)
                }, graceMs)
              }
            }
          }
          settle()
        })
        .catch((error) => {
          if (done) return
          lastError = error || lastError
          settle()
        })
    })
  })
}
```

**Step 4: 运行测试**

```powershell
node --test tests/features/playback/onlineSourceSelection.test.js
```

Expected: PASS。

**Step 5: 提交**

```powershell
git add web/src/features/playback/onlineSourceSelection.js web/tests/features/playback/onlineSourceSelection.test.js
git commit -m "feat(trailer): add parallel online source selection with trailer preference"
```

---

### Task 7：接入缓存、并行选择与失败记忆

**Files:**
- Modify: `web/src/features/playback/hooks/usePlayback.js:417-554`
- Modify: `web/src/features/playback/trailerPlayback.js`（复用判断函数，避免重复）

**Step 1: 改 `resolveOnlineSource`**

把现有实现替换为：

```js
const resolveOnlineSource = useCallback(async (item, { preferTrailer = false } = {}) => {
  const javID = Number(item?.id)
  const code = String(item?.code || '').trim()
  if (!Number.isFinite(javID) || javID <= 0 || !code) {
    throw new Error(
      zh(
        '该条目缺少番号，无法匹配在线片源',
        'This item has no code, so no online stream can be matched'
      )
    )
  }

  const cacheKey = `${code.toLowerCase()}:${javID}`
  if (preferTrailer) {
    const cached = getCachedTrailerSource(cacheKey)
    if (cached) return { code, source: cached }
  }

  const buildTasks = () => {
    const tasks = []
    if (isJavBossExtensionReady() && !isTrailerSourceFailed(cacheKey, 'extension')) {
      tasks.push({
        key: 'extension',
        promise: resolveOnlineStreamViaExtension(code).catch((error) => {
          markTrailerSourceFailed(cacheKey, 'extension')
          throw error
        }),
      })
    } else if (isOnlineStreamUserscriptReady() && !isTrailerSourceFailed(cacheKey, 'userscript')) {
      tasks.push({
        key: 'userscript',
        promise: resolveOnlineStreamViaUserscript(code).catch((error) => {
          markTrailerSourceFailed(cacheKey, 'userscript')
          throw error
        }),
      })
    }
    if (!isTrailerSourceFailed(cacheKey, 'backend')) {
      tasks.push({
        key: 'backend',
        promise: fetchJavOnlineStream(javID).catch((error) => {
          markTrailerSourceFailed(cacheKey, 'backend')
          throw error
        }),
      })
    }
    return tasks
  }

  let tasks = buildTasks()
  if (!tasks.length) {
    clearTrailerSourceCache(cacheKey)
    tasks = buildTasks()
  }
  const { source } = await selectOnlineSource(tasks, {
    preferTrailer,
    graceMs: preferTrailer ? 2500 : 0,
  })
  if (isPlayableOnlineSource(source)) {
    setCachedTrailerSource(cacheKey, source)
  }
  return { code, source }
}, [])
```

导入新增：

```js
import {
  clearTrailerSourceCache,
  getCachedTrailerSource,
  isTrailerSourceFailed,
  markTrailerSourceFailed,
  setCachedTrailerSource,
} from '@/features/playback/trailerSourceCache'
import {
  isPlayableOnlineSource,
  selectOnlineSource,
} from '@/features/playback/onlineSourceSelection'
```

**Step 2: 更新两个调用点**

- `handleJavOnlinePlay`：`resolveOnlineSource(item, { preferTrailer: false })`
- `handleJavTrailerPlay`：`resolveOnlineSource(item, { preferTrailer: true })`

**Step 3: 新增预解析方法**

在 `resolveOnlineSource` 之后加入：

```js
const prefetchJavTrailer = useCallback(
  (item) => {
    const code = String(item?.code || '').trim()
    const javID = Number(item?.id)
    if (!code || !Number.isFinite(javID) || javID <= 0) return
    const cacheKey = `${code.toLowerCase()}:${javID}`
    if (getCachedTrailerSource(cacheKey)) return
    resolveOnlineSource(item, { preferTrailer: true }).catch(() => {})
  },
  [resolveOnlineSource]
)
```

并把 `prefetchJavTrailer` 加入 hook 返回值（与 `handleJavTrailerPlay` 同处）。

**Step 4: 运行 lint**

```powershell
cd f:\myWorkspace\TraeProjects\JavBoss\web
npm run lint
```

Expected: PASS。

**Step 5: 提交**

```powershell
git add web/src/features/playback/hooks/usePlayback.js
git commit -m "feat(trailer): resolve sources in parallel with cache and failure memory"
```

---

### Task 8：详情页打开即预解析

**Files:**
- Modify: `web/src/App.jsx:473-490`（`javCardActions`）
- Modify: `web/src/features/jav/components/JavDetailRoute.jsx:56-110`

**Step 1: 暴露 action**

在 `App.jsx` 的 `usePlayback()` 解构中加入 `prefetchJavTrailer`（搜索 `handleJavTrailerPlay,` 附近）。

在 `javCardActions` 中加入：

```js
onPrefetchTrailer: prefetchJavTrailer,
```

**Step 2: 详情页触发**

在 `JavDetailRoute.jsx` 的 `useEffect` 区域追加：

```jsx
useEffect(() => {
  if (!detailItem?.code) return
  if (Array.isArray(detailItem.videos) && detailItem.videos.length > 0) return
  actions.onPrefetchTrailer?.(detailItem)
  // Only prefetch once per code; failures are remembered by the cache module.
  // eslint-disable-next-line react-hooks/exhaustive-deps
}, [detailItem?.id, detailItem?.code])
```

注意 `actions` 来自 `...actions`，不能放进依赖数组，否则每次渲染都会触发；用 `detailItem` 的 id/code 作为触发条件。

**Step 3: 运行 lint 与测试**

```powershell
cd f:\myWorkspace\TraeProjects\JavBoss\web
npm run lint
npm test
```

Expected: PASS。

**Step 4: 提交**

```powershell
git add web/src/App.jsx web/src/features/jav/components/JavDetailRoute.jsx
git commit -m "feat(trailer): prefetch the trailer source when the detail page opens"
```

---

### Task 9：播放器加载态与 HLS 参数优化

**Files:**
- Modify: `web/src/features/playback/hooks/usePlayback.js`（pending 文案）
- Modify: `web/src/utils/onlineHls.js:115-123`

**Step 1: 优化 pending 文案**

`handleJavTrailerPlay` 的 `openOnlinePlayer` 调用保持 pending，但把文件名改为“正在解析片源…”：

```js
openOnlinePlayer(
  { id: 0, code, filename: `${code} · ${zh('正在解析片源', 'Resolving source')}` },
  { pending: true, provider: zh('预告片', 'Trailer') }
)
```

**Step 2: 调整 hls.js 参数**

```js
const hls = new Hls({
  loader: Loader,
  pLoader: Loader,
  fLoader: Loader,
  enableWorker: false,
  lowLatencyMode: false,
  backBufferLength: 90,
  maxBufferLength: 30,
  maxMaxBufferLength: 60,
  capLevelToPlayerSize: true,
  startLevel: -1,
})
```

**Step 3: 运行测试与构建**

```powershell
cd f:\myWorkspace\TraeProjects\JavBoss\web
npm run lint
npm run build
```

Expected: PASS，`vite build` 成功。

**Step 4: 提交**

```powershell
git add web/src/features/playback/hooks/usePlayback.js web/src/utils/onlineHls.js
git commit -m "feat(trailer): tune player pending state and HLS buffering"
```

---

## 验收与部署

### 后端与前端全量验证

```powershell
cd f:\myWorkspace\TraeProjects\JavBoss
$env:GOCACHE = "f:\myWorkspace\TraeProjects\JavBoss\.gocache"
go test ./...

cd f:\myWorkspace\TraeProjects\JavBoss\web
npm test
npm run lint
npm run format:check
npm run build
```

### 本地部署

```powershell
cd f:\myWorkspace\TraeProjects\JavBoss
pwsh -NoProfile -ExecutionPolicy Bypass -File scripts/deploy-local.ps1
```

只改前端时可用 `-SkipBackend`。

### 人工验收

1. 打开 `http://localhost:8655`，进入任一详情页，确认封面 URL 为 `/jav/{code}/cover`，右键查看图片尺寸；低清文件应在启动后 15 秒起被逐个替换。
2. 用 F12 → Network 检查点击预告片后的请求：详情页打开时应已出现 `/jav/items/{id}/online-stream` 预请求；点击后不再串行等待扩展 45 秒。
3. 断开扩展/userscript 时，验证后端 sources 仍可回退播放。

---

## 第二阶段（本次不做）

后端视频代理入口：在 `internal/api` 新增 `/jav/online-proxy`，支持 `Range`、`Referer`、HLS manifest 重写与分片转发，前端把 `fetchOnlineResource` 的后备路径切到该代理。等第一档验证后再评估。
