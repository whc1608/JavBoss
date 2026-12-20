import { preferChineseTitle } from '@/features/jav/titleTranslation'
import { needsDetailRefresh } from '@/features/jav/javDetailRefresh'
import useJavFavoriteCount from '@/features/favorites/hooks/useJavFavoriteCount'
import { useEffect, useMemo } from 'react'
import { useMediaDetail } from '@/query/useMediaDetail'
import AppModal from '@/shared/ui/AppModal'
import JavDetail from '@/features/jav/components/JavDetail'
import useJavPreviews from '@/features/jav/hooks/useJavPreviews'
import useJavPresentation from '@/features/jav/hooks/useJavPresentation'
import { useStore } from '@/store'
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
  const { item, loading, error } = useMediaDetail('jav', itemId, initialItem)
  const deletedVideoIds = useStore((state) => state.javVideoDeletions[itemId])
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
  const presentation = useJavPresentation()
  const translateTitle = useStore((state) => preferChineseTitle(state.config))
  useDocumentTitle(buildJavDetailPageTitle(detailItem, translateTitle), { priority: 10 })
  const previews = useJavPreviews()
  useEffect(() => {
    if (detailItem && !loading) onLoaded(detailItem)
  }, [detailItem, loading, onLoaded])

  useEffect(() => {
    if (!detailItem?.code) return
    if (Array.isArray(detailItem.videos) && detailItem.videos.length > 0) return
    actions.onPrefetchTrailer?.(detailItem)
    // Prefetch once per item; failures are remembered by the trailer cache.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [detailItem?.id, detailItem?.code])

  const details = useStore((state) => state.details)

  // 推荐项只带最简记录就打开，服务端在后台刮削。轮询到元数据到达，
  // 让弹窗自己填满，省掉手动刷新。details.load 会把结果写回实体，
  // useMediaDetail 的 useMediaItem 订阅随即重新渲染。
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
      details
        .load('jav', { id: itemId }, { force: true })
        .then((loaded) => {
          if (cancelled || !loaded) return
          if (!needsDetailRefresh(loaded)) clearInterval(timer)
        })
        .catch(() => {})
    }, 2000)
    return () => {
      cancelled = true
      clearInterval(timer)
    }
  }, [shouldRefresh, itemId, details])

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
      item={detailItem}
      {...presentation}
      {...previews}
      detailView={{
        onClose,
        scrollTop: initialState.scrollTop,
        onScrollChange: (scrollTop) => onStateChange({ scrollTop }),
      }}
    />
  )
}
