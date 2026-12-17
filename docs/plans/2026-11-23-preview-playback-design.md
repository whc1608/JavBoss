# 详情页播放按钮：预告片秒弹与本地失败降级

## 背景

详情页大播放按钮当前在中本地影片存在时播本地正式片、无本地时走在线片源。用户希望：

1. 有本地影片 → 默认播本地（保持现状）
2. 无本地影片 → 播放在线预告片（Javxy trailer），且点击后立即弹出播放器、片源后台加载
3. 本地影片文件丢失 → 弹确认框询问是否改播预告片

项目里唯一的"预览片"是在线片源里的 Javxy trailer（`kind: "trailer"`）；本地没有独立预览片段。

## 架构

### 触发逻辑（`JavDetailModal.handlePlayClick`）

- `canPlay && hasLocalVideo` → `onPlay()` 播本地，不弹菜单
- 无本地 → `onPlayTrailer()`：立即弹出挂起播放器 + 后台解析
- 播放菜单（小箭头）保留：本地正式片 / 在线完整片 / 在线预告片

### 秒弹机制

`usePlayback` 新增 `openPendingOnlinePlayer(code, label)`：

- 立即调用 `openOnlinePlayer`，传入带 `pending: true` 的 playback 对象，播放器弹窗马上渲染加载态
- 后台跑现有解析链（扩展桥 → userscript → `fetchJavOnlineStream`）
- 解析成功后通过 playbackId 找到对应 playback，注入 `src/streamType/iframeUrl/referer/provider`
- `PlayerModal` 的 effect 监听 source 到位后再启动 video.js

### 本地失败降级

`playVideoWith` 的 `.catch` 识别"文件不存在"错误，弹确认框；确认后走 `openPendingOnlinePlayer`。其他错误照常 toast。

## 错误处理

- 预告片解析失败：播放器内显示错误 + 重试按钮（而非瞬时 toast）
- 验证要求 / 扩展未就绪：沿用现有对话框/提示
- 只有完整片无 trailer：播完整片并标注
- 竞态：playbackId 校验防止旧 Promise 注入新播放器

## 测试

- 纯函数单测：播放源选择（trailer 优先）、错误分类（文件丢失 vs 其他）
- 浏览器测试：无本地影片时按钮点击立即出现加载态播放器；本地播放失败弹确认框
