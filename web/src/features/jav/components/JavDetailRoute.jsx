import { preferChineseTitle } from '@/features/jav/titleTranslation'
import { needsDetailRefresh } from '@/features/jav/javDetailRefresh'
import useJavFavoriteCount from '@/features/favorites/hooks/useJavFavoriteCount'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { fetchJavItem } from '@/features/jav/api'
import AppModal from '@/shared/ui/AppModal'
import JavDetail from '@/features/jav/components/JavDetail'
import useJavPreviews from '@/features/jav/hooks/useJavPreviews'
import useJavPresentation from '@/features/jav/hooks/useJavPresentation'
import { useStore } from '@/store'
import { getErrorMessage } from '@/utils/errors'
import { zh } from '@/utils/i18n'
import useDocumentTitle from '@/shared/hooks/useDocumentTitle'
import { buildJavDetailPageTitle } from '@/navigation/pageTitle'

// Reuse the card's actions and editors while mounting details independently of the list.
export default function JavDetailRoute({
  itemId,
  initialItem,
  onLoaded,
  initialState,
  onStateChange,
  onClose,
  ...actions
}) {
  const [item, setItem] = useState(initialItem)
  const [error, setError] = useState('')
  const deletedVideoIds = useStore((state) => state.javVideoDeletions[itemId])
  const listedItem = useStore((state) =>
    state.javItems?.find((entry) => Number(entry.id) === itemId)
  )
  const updateItem = useCallback((updated) => {
    if (!updated?.id) return
    setItem(updated)
  }, [])

  const favoriteCount = useJavFavoriteCount('jav', item)
  const detailItem = useMemo(
    () =>
      item
        ? {
            ...item,
            favorite_count: favoriteCount,
            videos: (item.videos || []).filter(
              (video) => !deletedVideoIds?.includes(Number(video.id))
            ),
          }
        : null,
    [item, favoriteCount, deletedVideoIds]
  )
  const detailItems = useMemo(() => [detailItem], [detailItem])
  const { displayItems, ...presentation } = useJavPresentation(detailItems)
  const translateTitle = useStore((state) => preferChineseTitle(state.config))
  useDocumentTitle(buildJavDetailPageTitle(displayItems[0], translateTitle), { priority: 10 })
  const previews = useJavPreviews()
  useEffect(() => {
    if (detailItem) onLoaded(detailItem)
  }, [detailItem, onLoaded])

  useEffect(() => {
    if (!detailItem?.code) return
    if (Array.isArray(detailItem.videos) && detailItem.videos.length > 0) return
    actions.onPrefetchTrailer?.(detailItem)
    // Prefetch once per item; failures are remembered by the trailer cache.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [detailItem?.id, detailItem?.code])

  useEffect(() => {
    if (listedItem) updateItem(listedItem)
  }, [listedItem, updateItem])

  useEffect(() => {
    // Always refresh once: a background scrape may have replaced the cover file,
    // and the returned cover version must reach the image URL.
    let cancelled = false
    fetchJavItem(itemId)
      .then((loaded) => {
        if (!cancelled) updateItem(loaded)
      })
      .catch((err) => {
        if (!cancelled && !initialItem) setError(getErrorMessage(err))
      })
    return () => {
      cancelled = true
    }
  }, [initialItem, itemId, updateItem])

  // Recommendation rows create a minimal record and open instantly; the
  // server scrapes in the background. Poll until metadata arrives so the
  // modal fills itself in without a manual reload.
  const shouldRefresh = needsDetailRefresh(item)
  useEffect(() => {
    if (!shouldRefresh) return undefined
    let cancelled = false
    let attempts = 0
    const timer = setInterval(() => {
      if (cancelled || attempts >= 15) {
        clearInterval(timer)
        return
      }
      attempts += 1
      fetchJavItem(itemId)
        .then((loaded) => {
          if (cancelled) return
          // A background scrape may have replaced the cover file. Bump the
          // version so the modal re-fetches the image instead of showing the
          // cached recommendation thumbnail.
          updateItem({ ...loaded, cover_version: Date.now() })
          if (!needsDetailRefresh(loaded)) clearInterval(timer)
        })
        .catch(() => {})
    }, 2000)
    return () => {
      cancelled = true
      clearInterval(timer)
    }
  }, [shouldRefresh, itemId, updateItem])

  if (!item)
    return (
      <AppModal
        ariaLabel={zh('JAV 详情', 'JAV details')}
        onClose={onClose}
        zIndex={1300}
        contentClassName="w-full max-w-xl rounded-lg bg-white dark:bg-ui-surface p-6 shadow-xl"
      >
        <p role={error ? 'alert' : 'status'}>{error || zh('加载中…', 'Loading…')}</p>
        <button type="button" onClick={onClose} className="mt-4 rounded border px-3 py-1">
          {zh('关闭', 'Close')}
        </button>
      </AppModal>
    )
  return (
    <JavDetail
      {...actions}
      item={displayItems[0]}
      {...presentation}
      {...previews}
      onIdolPreviewUpdated={previews.handleIdolPreviewUpdated}
      onSeriesPreviewUpdated={previews.handleSeriesPreviewUpdated}
      detailView={{
        onClose,
        scrollTop: initialState.scrollTop,
        onScrollChange: (scrollTop) => onStateChange({ scrollTop }),
        onItemUpdated: updateItem,
      }}
    />
  )
}
