# 详情页预告片秒弹 Implementation Plan

**Goal:** 详情页大播放按钮：无本地影片时点播在线预告片并秒弹播放器；有本地影片时仍播本地；本地文件丢失时询问是否改播预告片。

**Architecture:** 前端改动为主。抽出纯函数 `classifyPlayError`（区分文件丢失）和 `pickTrailerSource`（trailer 优先）便于单测。`usePlayback` 增加 `openPendingTrailerPlayer`（立即弹挂起播放器，后台解析后按 playbackId 注入 source）。`PlayerModal` 识别 pending 状态显示加载态，source 到位后启动播放。

**Tech Stack:** React hooks, video.js, node:test 单测

---

### Task 1: 纯函数 - 源选择与错误分类

Files: Create `web/src/features/playback/trailerPlayback.js`, `web/tests/features/playback/trailerPlayback.test.js`

- `pickPreviewSource(sources)`: 有 `kind === 'trailer'` 优先，否则第一个有 stream_url/iframe_url 的
- `isLocalFileMissingError(err)`: 匹配「文件不存在/not exist/ENOENT/文件已被移动或删除」等
- 写测试：trailer 优先、无 trailer 回退完整片、错误分类正负例
- 跑 `node --test tests/features/playback/trailerPlayback.test.js`

### Task 2: usePlayback - 挂起播放器 + 后台解析

Files: Modify `web/src/features/playback/hooks/usePlayback.js`

- 新增 `updateOnlineSource(videoId, source)`：setPlayerOnline 合并更新（定位到当前 player）
- 新增 `openPendingTrailerPlayer(item)`：
  - `openOnlinePlayer({ id: 0, code, filename: code + ' · 预告片加载中' }, { pending: true, provider: '预告片' })`
  - 后台复用现有解析链（扩展桥/userscript/fetchJavOnlineStream），用 `pickPreviewSource` 选源
  - 成功后 `updateOnlineSource` 注入；失败通过 `online.error` 传播放器显示
  - 用 ref 记录 generation，close 或新播放时失效旧 Promise
- 导出到返回值

### Task 3: PlayerModal - pending 态与错误/重试

Files: Modify `web/src/features/playback/components/PlayerModal.jsx`

- `isOnline = Boolean(online?.src || online?.iframeUrl || online?.pending)`
- pending 时 `selectedSource` 返回 null，不跑 ffprobe；显示 `player-loading` + online.error 时显示错误+重试按钮
- 重试调用 `online.onRetry()`

### Task 4: 详情页按钮触发逻辑

Files: Modify `web/src/features/jav/components/JavDetailModal.jsx`, `useJavItemActions.js`, `JavDetail.jsx`, `App.jsx`

- `handlePlayClick`：有本地 → onPlay（现状）；无本地 → onPlayTrailer（新 prop）
- 菜单保留本地/在线选项
- `playVideoWith` 的 catch：文件丢失 → 弹确认框（复用 window.confirm），确认后 onPlayTrailer

### Task 5: 测试与部署

- 跑前端 3 个新/改测试、lint、build
- 部署前端 `pwsh -File scripts/deploy-local.ps1 -SkipBackend`
