package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"javboss/internal/common/logging"
	"javboss/internal/jav/online"
)

// registerOnlineHLSRelayRoutes mounts the HLS relay endpoints outside the
// cookie-auth group; each request is authorised by the relay capability token
// embedded in the rewritten playlist URLs (players such as libVLC cannot send
// session cookies).
func registerOnlineHLSRelayRoutes(router gin.IRoutes) {
	router.GET("/jav/online-hls/index.m3u8", getJavOnlineHLSIndex)
	router.GET("/jav/online-hls/res", getJavOnlineHLSResource)
}

func requireHLSRelayToken(c *gin.Context) bool {
	if online.ValidHLSRelayToken(c.Query("t")) {
		return true
	}
	respondLocalizedError(c, http.StatusUnauthorized, "播放凭证无效或已过期，请重试", "The playback token is invalid or expired; try again")
	return false
}

// getJavOnlineHLSIndex proxies an upstream HLS playlist and rewrites its URIs
// to server-side relay paths. Query parameters: u (upstream playlist URL),
// ref (optional Referer required by the provider CDN) and t (relay token).
func getJavOnlineHLSIndex(c *gin.Context) {
	if !requireHLSRelayToken(c) {
		return
	}
	upstream := strings.TrimSpace(c.Query("u"))
	referer := strings.TrimSpace(c.Query("ref"))
	if !isHTTPURL(upstream) {
		respondLocalizedError(c, http.StatusBadRequest, "播放地址无效", "Invalid playlist URL")
		return
	}
	if referer != "" && !isHTTPURL(referer) {
		referer = ""
	}
	playlist, err := online.RewriteHLSPlaylist(c.Request.Context(), upstream, referer)
	if err != nil {
		logging.Error("rewrite online hls playlist error: %v", err)
		respondLocalizedError(c, http.StatusBadGateway, "获取在线播放列表失败，请重试", "Failed to load the online playlist; try again")
		return
	}
	c.Header("Cache-Control", "no-store")
	body := []byte(playlist)
	// 显式给出长度：避免分块传输，libVLC 经本地代理读取播放列表时才稳定
	c.Header("Content-Length", strconv.Itoa(len(body)))
	c.Data(http.StatusOK, "application/vnd.apple.mpegurl", body)
}

// getJavOnlineHLSResource relays one resource (segment, key or init map) of a
// playlist previously rewritten by getJavOnlineHLSIndex. Query parameters:
// pid (playlist session), i (resource index inside that session) and t (relay token).
func getJavOnlineHLSResource(c *gin.Context) {
	if !requireHLSRelayToken(c) {
		return
	}
	pid := strings.TrimSpace(c.Query("pid"))
	index, err := strconv.Atoi(strings.TrimSpace(c.Query("i")))
	if pid == "" || err != nil || index < 0 {
		respondLocalizedError(c, http.StatusBadRequest, "播放资源参数无效", "Invalid resource parameters")
		return
	}
	data, contentType, err := online.FetchHLSResource(c.Request.Context(), pid, index)
	if err != nil {
		switch {
		case errors.Is(err, online.ErrHLSSessionNotFound), errors.Is(err, online.ErrHLSResourceNotFound):
			respondLocalizedError(c, http.StatusNotFound, "在线播放会话已过期，请重试", "The online playback session expired; try again")
		default:
			logging.Error("fetch online hls resource error: %v", err)
			respondLocalizedError(c, http.StatusBadGateway, "获取在线分片失败", "Failed to load the online segment")
		}
		return
	}
	if contentType == "" || strings.Contains(strings.ToLower(contentType), "text/html") {
		contentType = "application/octet-stream"
	}
	c.Header("Cache-Control", "private, max-age=300")
	c.Header("Content-Length", strconv.Itoa(len(data)))
	c.Data(http.StatusOK, contentType, data)
}

func isHTTPURL(raw string) bool {
	lower := strings.ToLower(raw)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}
