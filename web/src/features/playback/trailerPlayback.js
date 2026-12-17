const MISSING_FILE_PATTERNS = [
  /not\s+exist/i,
  /ENOENT/i,
  /文件不存在/,
  /已被移动|已移动/,
  /已被删除|已删除/,
]

// Prefer an actual trailer (Javxy sample stream); fall back to any playable
// online source when no trailer is available.
export function pickPreviewSource(sources) {
  if (!Array.isArray(sources)) return null
  const playable = sources.filter((source) => source && (source.stream_url || source.iframe_url))
  if (!playable.length) return null
  return (
    playable.find((source) => String(source.kind || '').toLowerCase() === 'trailer') || playable[0]
  )
}

// Only "the local file is gone" should offer the trailer fallback; other
// playback failures (mpv missing, permission, network) keep their own error.
export function isLocalFileMissingError(error) {
  const message = error instanceof Error ? error.message : String(error || '')
  return MISSING_FILE_PATTERNS.some((pattern) => pattern.test(message))
}
