# 在线播放与封面获取增强 Implementation Plan

**Goal:** 吸收「JAV老司机」脚本的两个能力：① Javxy 预告片主站+worker 双端点、代理状态探测、多画质返回与播放器画质切换；② JavDB 无水印 CDN 封面规范化 + 下载后低清校验触发换源。

**Architecture:** 后端 `internal/jav/online/javxy.go` 改端点/探测/返回画质；`Source` 加 `Qualities map[string]string`；API 透传。`internal/jav/scrape/cover` 加 URL 规范化（tp.spfcas→c0.jdbstatic 去水印）与宽度校验（<480 判低清继续换 provider）。前端 `PlayerModal` 在线 HLS 播放时在控制栏加画质下拉，切换时重新 `startOnlineHlsPlayback`。

**Tech Stack:** Go (net/http, image.DecodeConfig), React, video.js

---

### Task 1: 后端 Source 加画质字段 + 端点/探测

Files: Modify `internal/jav/online/types.go`, `javxy.go`, `internal/api/jav_online_api.go`

- `Source` 加 `Qualities map[string]string json:"qualities"`
- javxy: 主站 `javxy.cc.cd` 优先，失败切 worker；请求前查 `/api/trailers/proxy/status`（5s）；返回时带上 `payload.Qualities`
- API 透传 qualities
- 测试：端点切换、qualities 透传

### Task 2: 封面 URL 规范化 + 低清校验

Files: Modify `internal/jav/scrape/cover/queue.go`, 新 `normalize.go` + 测试

- `normalizeCoverURL(url)`: tp.spfcas.com/xxx/small_covers/... → c0.jdbstatic.com/small_covers/...
- `downloadCover` 下载后 DecodeConfig 校验宽度，<480 返回 errInvalidCover
- 测试：URL 规范化正反例、低清触发换源

### Task 3: 前端画质下拉

Files: Modify `PlayerModal.jsx`, `onlineHls.js`

- online 对象带 `qualities` 时渲染下拉；选画质后重新 startOnlineHlsPlayback
- 测试：质量选择逻辑

### Task 4: 测试 + 部署

- go test 相关包、前端单测/lint/build、部署
