// 「含本地」拆成按作用域独立的偏好：主列表与卡片相似推荐各自一份，
// 互不影响。每个作用域有自己的默认值，并各自持久化。
//
// 之前的实现是单一全局开关，改一处会连带影响另一处：想让推荐看到新作品，
// 结果作品库也被放开成「含元数据」；反过来又会让推荐只剩本地片子。

export const INCLUDE_LOCAL_SCOPES = ['list', 'similar']

const STORAGE_PREFIX = 'javboss:include-local:'
const EVENT_NAME = 'javboss:include-local-change'

// 列表默认含本地（用户主动打开这个页面就是想看自己的片子），
// 推荐默认不含本地（推荐的意义在于发现还没入库的作品）。
const DEFAULTS = {
  list: true,
  similar: false,
}

function scopeKey(scope) {
  return STORAGE_PREFIX + (INCLUDE_LOCAL_SCOPES.includes(scope) ? scope : 'list')
}

export function defaultIncludeLocal(scope) {
  return DEFAULTS[scope] ?? DEFAULTS.list
}

export function readIncludeLocal(scope) {
  const fallback = defaultIncludeLocal(scope)
  try {
    const value = window.localStorage.getItem(scopeKey(scope))
    return value === null ? fallback : value === '1'
  } catch {
    return fallback
  }
}

export function writeIncludeLocal(scope, value) {
  const next = Boolean(value)
  try {
    window.localStorage.setItem(scopeKey(scope), next ? '1' : '0')
  } catch {
    // ignore storage failures
  }
  window.dispatchEvent(new CustomEvent(EVENT_NAME, { detail: { scope, value: next } }))
}

export function subscribeIncludeLocal(scope, handler) {
  const listener = (event) => {
    if (event.detail?.scope !== scope) return
    handler(Boolean(event.detail.value))
  }
  window.addEventListener(EVENT_NAME, listener)
  return () => window.removeEventListener(EVENT_NAME, listener)
}
