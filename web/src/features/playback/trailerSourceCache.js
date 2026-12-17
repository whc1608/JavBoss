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

function ttlOf(value, fallback) {
  const ttl = Number(value)
  return Number.isFinite(ttl) ? ttl : fallback
}

function readJSON(key) {
  const raw = memorySources.get(key)
  if (raw) {
    try {
      return JSON.parse(raw)
    } catch {
      return null
    }
  }
  const store = storage()
  if (!store) return null
  try {
    const stored = store.getItem(key)
    return stored ? JSON.parse(stored) : null
  } catch {
    return null
  }
}

function writeJSON(key, value) {
  const raw = JSON.stringify(value)
  memorySources.set(key, raw)
  const store = storage()
  if (!store) return
  try {
    store.setItem(key, raw)
  } catch {
    // Quota or privacy mode: the in-memory copy still works.
  }
}

function removeKey(key) {
  memorySources.delete(key)
  const store = storage()
  if (!store) return
  try {
    store.removeItem(key)
  } catch {
    // Ignore unavailable storage.
  }
}

export function getCachedTrailerSource(cacheKey) {
  if (!cacheKey) return null
  const entry = readJSON(SOURCE_PREFIX + cacheKey)
  if (!entry?.source) return null
  if (Date.now() - Number(entry.at || 0) >= ttlOf(entry.ttlMs, SOURCE_TTL_MS)) {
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
  const entry = readJSON(FAIL_PREFIX + cacheKey) || {}
  const failures = entry.failures && typeof entry.failures === 'object' ? entry.failures : {}
  failures[sourceKey] = { at: Date.now(), ttlMs }
  writeJSON(FAIL_PREFIX + cacheKey, { failures })
}

export function isTrailerSourceFailed(cacheKey, sourceKey) {
  if (!cacheKey || !sourceKey) return false
  const entry = readJSON(FAIL_PREFIX + cacheKey)
  const record = entry?.failures?.[sourceKey]
  if (!record) return false
  if (Date.now() - Number(record.at || 0) >= ttlOf(record.ttlMs, FAIL_TTL_MS)) {
    delete entry.failures[sourceKey]
    if (Object.keys(entry.failures).length > 0) writeJSON(FAIL_PREFIX + cacheKey, entry)
    else removeKey(FAIL_PREFIX + cacheKey)
    return false
  }
  return true
}

export function clearTrailerSourceCache(cacheKey) {
  if (!cacheKey) return
  removeKey(SOURCE_PREFIX + cacheKey)
  removeKey(FAIL_PREFIX + cacheKey)
}
