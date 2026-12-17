import { useCallback, useEffect, useRef, useState } from 'react'

import {
  fetchJavJLRatingRefresh,
  openJavJLRatingBrowser,
  startJavJLRatingRefresh,
} from '@/features/jav/api'
import { getErrorMessage } from '@/utils/errors'
import { zh } from '@/utils/i18n'

const POLL_INTERVAL_MS = 3000

function progressPercent(state) {
  const total = Number(state?.total) || 0
  const done = Number(state?.done) || 0
  if (total <= 0) return 0
  return Math.min(100, Math.round((done / total) * 100))
}

function formatTime(value) {
  if (!value) return ''
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleString(undefined, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  })
}

// JavLibraryRatingPanel drives the weekly JavLibrary score sweep.
//
// The sweep needs a real browser because JavLibrary sits behind Cloudflare, so
// the panel exposes the two steps the operator actually performs: open the
// scraping browser once to clear the challenge, then start the batch and watch
// its progress.
export default function JavLibraryRatingPanel() {
  const [state, setState] = useState(null)
  const [loading, setLoading] = useState(true)
  const [starting, setStarting] = useState(false)
  const [openingBrowser, setOpeningBrowser] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const pollRef = useRef(null)

  const refresh = useCallback(async ({ signal } = {}) => {
    try {
      const payload = await fetchJavJLRatingRefresh({ signal })
      setState(payload)
      return payload
    } catch (err) {
      if (!signal?.aborted) setError(getErrorMessage(err))
      return null
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    refresh({ signal: controller.signal }).finally(() => {
      if (!controller.signal.aborted) setLoading(false)
    })
    return () => controller.abort()
  }, [refresh])

  // Poll only while a sweep runs, so an idle settings page makes no requests.
  useEffect(() => {
    if (!state?.running) return undefined
    const timer = window.setInterval(async () => {
      const payload = await refresh()
      if (payload && !payload.running) {
        window.clearInterval(timer)
      }
    }, POLL_INTERVAL_MS)
    pollRef.current = timer
    return () => {
      window.clearInterval(timer)
      pollRef.current = null
    }
  }, [state?.running, refresh])

  const handleStart = async () => {
    setError('')
    setNotice('')
    setStarting(true)
    try {
      const payload = await startJavJLRatingRefresh()
      setState(payload)
      setNotice(
        zh(
          '已开始抓取。抓取期间请勿关闭弹出的浏览器窗口。',
          'Sweep started. Keep the browser window open while it runs.'
        )
      )
    } catch (err) {
      setError(getErrorMessage(err))
    } finally {
      setStarting(false)
    }
  }

  const handleOpenBrowser = async () => {
    setError('')
    setNotice('')
    setOpeningBrowser(true)
    try {
      const payload = await openJavJLRatingBrowser()
      if (payload?.challenge_cleared) {
        setNotice(
          zh(
            '浏览器验证已通过，可以直接开始抓取。',
            'The browser check passed; you can start the sweep.'
          )
        )
      } else {
        setNotice(
          zh(
            '已打开抓取浏览器，请在窗口中完成 Cloudflare 验证后关闭它。',
            'Scraping browser opened. Clear the Cloudflare check in the window, then close it.'
          )
        )
      }
    } catch (err) {
      setError(getErrorMessage(err))
    } finally {
      setOpeningBrowser(false)
    }
  }

  const running = Boolean(state?.running)
  const percent = progressPercent(state)
  const total = Number(state?.total) || 0
  const done = Number(state?.done) || 0
  const rated = Number(state?.rated) || 0
  const missing = Number(state?.missing) || 0
  const failed = Number(state?.failed) || 0

  return (
    <section className="rounded-2xl border border-zinc-200 bg-white p-5 shadow-sm dark:border-ui-border dark:bg-ui-surface">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h4 className="text-[13px] font-semibold text-zinc-800 dark:text-ui-text">
            {zh('JavLibrary 评分批量抓取', 'JavLibrary Rating Sweep')}
          </h4>
          <p className="mt-1 text-xs leading-5 text-zinc-500 dark:text-ui-faint">
            {zh(
              '抓取全库作品的 JavLibrary 用户评分。抓取通过独立浏览器窗口进行，首次需要手动通过一次 Cloudflare 验证，之后会自动复用。',
              'Scrapes JavLibrary user scores for the whole library through a dedicated browser window. The first run needs one manual Cloudflare check; later runs reuse it.'
            )}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <button
            type="button"
            onClick={handleOpenBrowser}
            disabled={running || openingBrowser}
            className="rounded-lg border border-zinc-200 px-3 py-1.5 text-xs text-zinc-700 transition hover:bg-zinc-50 disabled:opacity-60 dark:border-ui-border dark:text-ui-secondary dark:hover:bg-ui-hover"
          >
            {openingBrowser ? zh('正在打开…', 'Opening...') : zh('打开抓取浏览器', 'Open browser')}
          </button>
          <button
            type="button"
            onClick={handleStart}
            disabled={running || starting || loading}
            className="rounded-lg bg-ui-primary px-3 py-1.5 text-xs font-medium text-white transition hover:bg-ui-primary-hover disabled:opacity-60"
          >
            {running
              ? zh('抓取中…', 'Running...')
              : starting
                ? zh('正在启动…', 'Starting...')
                : zh('开始抓取', 'Start sweep')}
          </button>
        </div>
      </div>

      {error ? (
        <div
          className="mt-4 rounded-lg bg-red-50 px-3 py-2 text-xs text-red-600 dark:bg-red-950 dark:text-red-300"
          role="alert"
        >
          {error}
        </div>
      ) : null}
      {notice ? (
        <div className="mt-4 rounded-lg bg-emerald-50 px-3 py-2 text-xs text-emerald-700 dark:bg-emerald-950 dark:text-emerald-300">
          {notice}
        </div>
      ) : null}

      {running || total > 0 ? (
        <div className="mt-4">
          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-zinc-500 dark:text-ui-faint">
            <span className="tabular-nums">
              {zh('进度', 'Progress')}：{done}/{total || '—'}（{percent}%）
            </span>
            {running ? (
              <span className="inline-flex items-center gap-1.5 text-emerald-600 dark:text-emerald-300">
                <span className="h-1.5 w-1.5 rounded-full bg-current" aria-hidden="true" />
                {zh('进行中', 'Running')}
              </span>
            ) : (
              <span className="tabular-nums">
                {zh('完成于', 'Finished')} {formatTime(state?.finished_at) || '—'}
              </span>
            )}
          </div>
          <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-zinc-100 dark:bg-ui-muted">
            <div
              className="h-full rounded-full bg-ui-primary transition-[width] duration-300"
              style={{ width: `${percent}%` }}
            />
          </div>
          <div className="mt-3 grid grid-cols-3 gap-2 text-center">
            <div className="rounded-lg bg-zinc-50 px-2 py-2 dark:bg-ui-muted">
              <div className="text-sm font-semibold tabular-nums text-emerald-600 dark:text-emerald-300">
                {rated}
              </div>
              <div className="text-[10px] text-zinc-500 dark:text-ui-faint">
                {zh('已评到分', 'Scored')}
              </div>
            </div>
            <div className="rounded-lg bg-zinc-50 px-2 py-2 dark:bg-ui-muted">
              <div className="text-sm font-semibold tabular-nums text-zinc-600 dark:text-ui-secondary">
                {missing}
              </div>
              <div className="text-[10px] text-zinc-500 dark:text-ui-faint">
                {zh('无评分', 'Unrated')}
              </div>
            </div>
            <div className="rounded-lg bg-zinc-50 px-2 py-2 dark:bg-ui-muted">
              <div className="text-sm font-semibold tabular-nums text-amber-600 dark:text-amber-300">
                {failed}
              </div>
              <div className="text-[10px] text-zinc-500 dark:text-ui-faint">
                {zh('失败', 'Failed')}
              </div>
            </div>
          </div>
          {state?.error ? (
            <p className="mt-2 text-xs text-amber-600 dark:text-amber-300">{state.error}</p>
          ) : null}
        </div>
      ) : null}

      {!running && !loading ? (
        <p className="mt-4 text-[11px] leading-5 text-zinc-500 dark:text-ui-faint">
          {zh(
            '只抓取尚未记录评分的作品；已抓过的条目会跳过。',
            'Only titles without a stored score are scraped; existing scores are skipped.'
          )}
        </p>
      ) : null}
    </section>
  )
}
