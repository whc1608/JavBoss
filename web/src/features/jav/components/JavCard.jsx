import ScreenshotButton from '@/features/video/components/ScreenshotButton'
import UncensoredBadge from '@/features/jav/components/UncensoredBadge'
import { memo, useContext, useEffect, useMemo, useRef, useState } from 'react'
import Tooltip from '@/shared/ui/Tooltip'
import CropRoundedIcon from '@mui/icons-material/CropRounded'
import JavScreenshotsModal from '@/features/jav/components/JavScreenshotsModal'
import JavCoverCropModal from '@/features/jav/components/JavCoverCropModal'
import useJavItemActions from '@/features/jav/hooks/useJavItemActions'
import { fetchJavSimilar, fetchJavSimilarFresh, resolveJavByCode } from '@/features/jav/api'
import { JavCoverImage, IdolTagList, JavTagList } from '@/features/jav/components/JavCardTags'
import { JavDetailNavigationContext } from '@/navigation/javDetailNavigation'
import { getErrorMessage } from '@/utils/errors'
import { getJavDisplayTitle } from '@/utils/jav'
import { preferChineseTitle } from '@/features/jav/titleTranslation'
import { useStore } from '@/store'
import { zh } from '@/utils/i18n'
import { Rating, Popper, ClickAwayListener, IconButton } from '@mui/material'
import VideoLibraryOutlinedIcon from '@mui/icons-material/VideoLibraryOutlined'
import AutoAwesomeRoundedIcon from '@mui/icons-material/AutoAwesomeRounded'
import RefreshRoundedIcon from '@mui/icons-material/RefreshRounded'
import RestartAltRoundedIcon from '@mui/icons-material/RestartAltRounded'
import FavoriteRoundedIcon from '@mui/icons-material/FavoriteRounded'
import FavoriteBorderRoundedIcon from '@mui/icons-material/FavoriteBorderRounded'
import RemoveCircleOutlineRoundedIcon from '@mui/icons-material/RemoveCircleOutlineRounded'
import CheckBoxRoundedIcon from '@mui/icons-material/CheckBoxRounded'
import CheckBoxOutlineBlankRoundedIcon from '@mui/icons-material/CheckBoxOutlineBlankRounded'
import LocalOfferOutlinedIcon from '@mui/icons-material/LocalOfferOutlined'
import LinkRoundedIcon from '@mui/icons-material/LinkRounded'
import StarRoundedIcon from '@mui/icons-material/StarRounded'
import StarBorderRoundedIcon from '@mui/icons-material/StarBorderRounded'
import SearchIcon from '@mui/icons-material/Search'
import PhotoLibraryOutlinedIcon from '@mui/icons-material/PhotoLibraryOutlined'
import OpenInNewIcon from '@mui/icons-material/OpenInNew'
import { ReleaseIcon, DurationIcon, RatingIcon } from '@/features/jav/components/JavMetadataIcons'
import VideocamOutlinedIcon from '@mui/icons-material/VideocamOutlined'
import SmartDisplayOutlinedIcon from '@mui/icons-material/SmartDisplayOutlined'
import CollectionsBookmarkOutlinedIcon from '@mui/icons-material/CollectionsBookmarkOutlined'
import { StudioCard } from '@/features/jav/components/JavStudioView'
import { SeriesCard } from '@/features/jav/components/JavSeriesView'
import { IdolCard } from '@/features/jav/components/JavIdolGrid'
import { MovieEdit } from '@mui/icons-material'
import { JavItemEditors } from '@/features/jav/components/JavItemEditors'
import WatchTimeIcons from '@/features/playback/components/WatchTimeIcons'

function normalizeRatingCode(value) {
  return String(value || '')
    .trim()
    .toUpperCase()
    .replace(/[_ ]+/g, '-')
}

function similarDayKey() {
  const now = new Date()
  return `${now.getFullYear()}-${now.getMonth() + 1}-${now.getDate()}`
}

const similarBatchSize = 5

function JavCard(props) {
  const { portrait = false, highSaturationTags = true } = props
  const [screenshots, setScreenshots] = useState(null)
  const canViewScreenshots = props.item?.videos?.some((video) => video?.id > 0)
  const [coverCropEditorOpen, setCoverCropEditorOpen] = useState(false)
  const openJavDetail = useContext(JavDetailNavigationContext)
  const translateTitle = useStore((state) => preferChineseTitle(state.config))
  const [similarAnchorEl, setSimilarAnchorEl] = useState(null)
  const [similarItems, setSimilarItems] = useState(null)
  const [similarJlRatings, setSimilarJlRatings] = useState({})
  const [similarNote, setSimilarNote] = useState('')
  const [similarPage, setSimilarPage] = useState(0)
  // 推荐面板有自己的开关，与主列表互不影响：默认不含本地，方便发现新作品。
  const similarIncludeLocal = useStore((state) => state.javSimilarIncludeLocal !== false)
  const setSimilarIncludeLocal = useStore((state) => state.setJavSimilarIncludeLocal)
  const [similarLoading, setSimilarLoading] = useState(false)
  const [similarError, setSimilarError] = useState('')
  const similarCloseTimerRef = useRef(null)
  const similarRequestRef = useRef(0)
  const similarCacheRef = useRef(new Map())
  const clearSimilarCloseTimer = () => {
    if (similarCloseTimerRef.current) {
      window.clearTimeout(similarCloseTimerRef.current)
      similarCloseTimerRef.current = null
    }
  }
  const scheduleSimilarClose = () => {
    clearSimilarCloseTimer()
    similarCloseTimerRef.current = window.setTimeout(() => {
      setSimilarAnchorEl(null)
    }, 250)
  }
  const mergeJlRatings = (items, requestSeq) => {
    const codes = items.map((row) => normalizeRatingCode(row?.code)).filter(Boolean)
    const bridge = typeof window === 'undefined' ? null : window.__JAVBOSS_ONLINE_BRIDGE__
    if (!codes.length || typeof bridge?.fetchJavLibraryRatings !== 'function') return
    bridge
      .fetchJavLibraryRatings(codes)
      .then((ratings) => {
        if (similarRequestRef.current !== requestSeq) return
        if (ratings && typeof ratings === 'object') {
          setSimilarJlRatings(ratings)
        }
      })
      .catch(() => {})
  }
  const mergeExternalVideos = (items, requestSeq) => {
    const bridge = typeof window === 'undefined' ? null : window.__JAVBOSS_ONLINE_BRIDGE__
    const code = normalizeRatingCode(props.item?.code)
    if (!code || typeof bridge?.fetchRelatedVideos !== 'function') return
    bridge
      .fetchRelatedVideos(code)
      .then((rows) => {
        if (similarRequestRef.current !== requestSeq) return
        if (!Array.isArray(rows) || !rows.length) return
        const known = new Set(items.map((row) => normalizeRatingCode(row?.code)))
        const extra = []
        for (const row of rows) {
          const rowCode = normalizeRatingCode(row?.code)
          if (!rowCode || known.has(rowCode)) continue
          known.add(rowCode)
          extra.push({
            id: 0,
            code: rowCode.toUpperCase(),
            title: row.title || '',
            zh_title: '',
            rating: 0,
            favorite_rating: 0,
            cover_url: row.cover || '',
            external: true,
          })
          if (extra.length >= 3) break
        }
        if (!extra.length) return
        setSimilarItems([...items, ...extra])
      })
      .catch(() => {})
  }
  const loadSimilar = async (includeLocal, { refresh = false } = {}) => {
    const javID = Number(props.item?.id)
    if (!Number.isFinite(javID) || javID <= 0) return
    const cacheKey = `${javID}:${includeLocal ? 1 : 0}:${similarDayKey()}`
    if (!refresh) {
      const cached = similarCacheRef.current.get(cacheKey)
      if (cached) {
        const requestSeq = (similarRequestRef.current += 1)
        setSimilarError('')
        setSimilarLoading(false)
        setSimilarItems(cached.items)
        setSimilarNote(cached.note || '')
        mergeJlRatings(cached.items, requestSeq)
        mergeExternalVideos(cached.items, requestSeq)
        return
      }
    }
    const requestSeq = (similarRequestRef.current += 1)
    setSimilarLoading(true)
    setSimilarError('')
    setSimilarNote('')
    setSimilarJlRatings({})
    let items = []
    let stale = false
    let note = ''
    const controller = typeof AbortController === 'function' ? new AbortController() : null
    const timer = controller ? window.setTimeout(() => controller.abort(), 16000) : null
    try {
      try {
        const data = await fetchJavSimilarFresh(javID, {
          includeLocal,
          refresh,
          signal: controller?.signal,
        })
        items = Array.isArray(data?.items) ? data.items : []
        stale = Boolean(data?.stale) || Boolean(data?.error)
        note = String(data?.note || '')
      } catch {
        const data = await fetchJavSimilar(javID, { includeLocal })
        items = Array.isArray(data?.items) ? data.items : []
        stale = true
        note = zh(
          '线上推荐暂不可用，已显示本地推荐',
          'Online recommendations unavailable, showing local picks'
        )
      }
      if (similarRequestRef.current !== requestSeq) return
      setSimilarItems(items)
      setSimilarNote(note)
      similarCacheRef.current.set(cacheKey, { items, stale, note })
      mergeJlRatings(items, requestSeq)
      mergeExternalVideos(items, requestSeq)
    } catch (error) {
      if (similarRequestRef.current !== requestSeq) return
      setSimilarItems([])
      setSimilarError(getErrorMessage(error))
    } finally {
      if (timer) window.clearTimeout(timer)
      if (similarRequestRef.current === requestSeq) setSimilarLoading(false)
    }
  }
  const handleToggleSimilar = async (event) => {
    event.stopPropagation()
    clearSimilarCloseTimer()
    if (similarAnchorEl) {
      setSimilarAnchorEl(null)
      return
    }
    setSimilarAnchorEl(event.currentTarget)
    if (similarLoading) return
    await loadSimilar(similarIncludeLocal)
  }
  const similarSortedItems = useMemo(() => {
    const list = Array.isArray(similarItems) ? [...similarItems] : []
    const ratingOf = (row) => {
      const jlRating = similarJlRatings[normalizeRatingCode(row?.code)]
      if (Number.isFinite(jlRating)) return jlRating
      return Number(row?.rating) || 0
    }
    return list.sort(
      (left, right) =>
        ratingOf(right) - ratingOf(left) ||
        (Number(right?.favorite_rating) || 0) - (Number(left?.favorite_rating) || 0)
    )
  }, [similarItems, similarJlRatings])
  // Recommendation rows page five at a time; reaching the end wraps around so
  // "refresh" never dead-ends on a short last page.
  const similarPageCount = Math.max(1, Math.ceil(similarSortedItems.length / similarBatchSize))
  const similarDisplayItems = useMemo(() => {
    const total = similarSortedItems.length
    if (!total) return []
    const start = ((similarPage % similarPageCount) * similarBatchSize) % total
    const size = Math.min(similarBatchSize, total)
    const rows = []
    for (let index = 0; index < size; index += 1) {
      rows.push(similarSortedItems[(start + index) % total])
    }
    return rows
  }, [similarSortedItems, similarPage, similarPageCount])
  const handleNextSimilarBatch = () => {
    if (similarLoading || similarPageCount <= 1) return
    setSimilarPage((page) => (page + 1) % similarPageCount)
  }
  useEffect(() => {
    setSimilarPage(0)
  }, [similarItems])
  // 「含本地」是全局开关，改了之后已打开的推荐面板要跟着重新拉取，
  // 否则用户会看到和开关状态不一致的旧结果。
  // 用 ref 读取最新的 anchor/loader，避免把整个 loadSimilar 塞进依赖数组。
  const similarIncludeLocalRef = useRef(similarIncludeLocal)
  const similarReloadRef = useRef(null)
  similarReloadRef.current = () => {
    if (!similarAnchorEl) return
    similarCacheRef.current.clear()
    loadSimilar(similarIncludeLocal, { refresh: true })
  }
  useEffect(() => {
    if (similarIncludeLocalRef.current === similarIncludeLocal) return
    similarIncludeLocalRef.current = similarIncludeLocal
    similarReloadRef.current?.()
  }, [similarIncludeLocal])
  const coverButtonSizeClassName = portrait ? 'h-7 w-7' : 'h-8 w-8'
  const coverSmallButtonSizeClassName = portrait ? 'h-6 w-6' : 'h-7 w-7'
  const favoriteRatingIconSize = portrait ? 18 : 21
  const model = useJavItemActions({
    ...props,
    showFullFavoriteRating: portrait ? false : props.showFullFavoriteRating,
  })
  const {
    checked,
    cover,
    item,
    handleOpenDetail,
    code,
    handlePlay,
    canPlay,
    setFavoriteRatingEditing,
    setFavoriteRatingPreview,
    favoriteRatingError,
    favoriteRatingPreview,
    hasFavoriteRatingTooltipValue,
    favoriteRatingTooltipValue,
    favoriteRatingSaving,
    favoriteRating,
    favoriteRatingWidth,
    handleFavoriteRatingChange,
    favoriteRatingEditing,
    onToggleSelect,

    selectionDisabled,
    externalLinks,
    handleExternalLinkClick,
    handleOpenCustomTags,
    favoriteCount,
    handleOpenJavFavorites,
    handleOpenCoverPreview,
    onManageVideoPlayAtTime,
    titleText,
    titleClampStyle,
    codeText,
    mainTitle,
    releaseText,
    durationText,
    studioText,
    buildStudioFilterHref,
    canFilterStudio,
    handleFilterLinkClick,
    onStudioClick,
    handleStudioHoverStart,
    scheduleHoverClose,
    hideStudio,
    hideSeries,
    seriesText,
    buildSeriesFilterHref,
    preferredSeries,
    canFilterSeries,
    onSeriesClick,
    handleSeriesHoverStart,

    previewStudio,
    studioHoverAnchorEl,
    clearHoverCloseTimer,
    onPrefixClick,
    onOpenStudioFavorites,
    onOpenSeriesFavorites,
    previewSeries,
    seriesHoverAnchorEl,
    hideIdols,

    idolTagMaxRows,
    preferChineseName,
    buildIdolFilterHref,
    onIdolClick,
    handleIdolHoverStart,
    previewIdol,
    idolHoverAnchorEl,
    onOpenFavorites,
    handleOpenIdolCoverEditor,
    handleOpenIdolEditor,
    handleOpenSeriesEditor,
    coverAspectPercent,
    showIdolWorkCount,
    hideTags,
    tags,
    tagMaxRows,
    buildTagFilterHref,
    onTagClick,
    handleOpenEditor,
    hideActions,
    openFileLabel,
    handleOpenFile,
    handleOpenVideoManager,
  } = model
  const selectable = onToggleSelect && Number(item?.id) > 0
  const handleCoverClick = (event, action) => {
    if (selectable && (event.ctrlKey || event.metaKey)) {
      event.stopPropagation()
      if (!selectionDisabled) onToggleSelect(item)
      return
    }
    action(event)
  }
  const videoCount = Array.isArray(item?.videos) ? item.videos.length : 0
  const metadataTextClassName = portrait ? 'text-[11px] leading-4 tracking-tight' : 'text-xs'
  const fullDurationText = durationText || zh('时长未知', 'Unknown duration')
  const compactDurationText = item?.duration_min ? `${item.duration_min} min` : '—'
  const showStudio = !hideStudio && Boolean(studioText)
  const showSeries = !hideSeries && Boolean(seriesText)
  // 卡片上的 JL 评分直接取库里的值；为 0 表示没有抓到或该作品无评分。
  const jlRating = Number(item?.jl_rating) > 0 ? Number(item.jl_rating) : 0
  const hasJlRating = jlRating > 0
  const studioMetadata = showStudio ? (
    <span
      className={`flex min-w-0 items-center overflow-hidden ${portrait && showSeries ? 'max-w-[50%] flex-none' : 'flex-1'} ${portrait ? 'gap-0.5' : 'gap-1'}`}
    >
      <Tooltip title={zh('片商', 'Studio')} arrow>
        <span className="inline-flex shrink-0">
          <VideocamOutlinedIcon
            sx={{ fontSize: portrait ? 12 : 16 }}
            className="shrink-0 text-sky-600 dark:text-sky-300"
          />
        </span>
      </Tooltip>
      <a
        href={buildStudioFilterHref(item.studio)}
        title={studioText}
        className={`block min-w-0 truncate text-left ${
          canFilterStudio
            ? 'cursor-pointer hover:text-ui-primary-hover hover:underline dark:hover:text-blue-300'
            : ''
        }`}
        onClick={(event) =>
          handleFilterLinkClick(event, () => {
            if (canFilterStudio) onStudioClick(item.studio)
          })
        }
        onMouseEnter={(event) => handleStudioHoverStart(item.studio, event)}
        onMouseLeave={scheduleHoverClose}
      >
        {studioText}
      </a>
    </span>
  ) : null
  return (
    <>
      <div
        className={`jav-card flex flex-col overflow-hidden rounded-lg border bg-white shadow-sm transition hover:shadow-lg dark:bg-ui-surface ${checked ? 'border-sky-400 ring-2 ring-sky-200 dark:border-sky-400 dark:ring-sky-800' : ''}`}
        style={portrait ? { containerType: 'inline-size' } : undefined}
      >
        <div
          className={`card-hover-scope group relative shrink-0 overflow-hidden bg-white dark:bg-ui-surface ${favoriteRatingEditing ? 'jav-card-rating-editing' : ''}`}
          style={{ aspectRatio: portrait ? `100 / ${coverAspectPercent}` : '800 / 538' }}
        >
          {cover ? (
            <JavCoverImage
              src={cover}
              alt={item?.code || zh('JAV 封面', 'JAV cover')}
              portrait={portrait}
              cropPosition={item?.cover_crop_position}
            />
          ) : (
            <div className="flex h-full w-full items-center justify-center bg-gradient-to-br from-gray-100 to-gray-200 text-lg font-semibold text-gray-600 dark:from-ui-muted dark:to-ui-hover dark:text-ui-secondary">
              {item?.code || zh('未知番号', 'Unknown code')}
            </div>
          )}
          <button
            type="button"
            className="jav-card-cover-action card-modal-trigger absolute inset-0 z-[1] cursor-pointer"
            onClick={(event) => handleCoverClick(event, handleOpenDetail)}
            aria-label={zh(`查看 ${code || 'JAV'} 详情`, `View ${code || 'JAV'} details`)}
          />
          <div className="jav-card-cover-action card-hover-focus-visible pointer-events-none absolute inset-0 z-[2] flex items-center justify-center bg-black/0 text-white opacity-0 transition-opacity group-hover:opacity-100">
            <button
              onClick={(event) => handleCoverClick(event, handlePlay)}
              disabled={!canPlay}
              className={`card-modal-trigger rounded-full ${portrait ? 'p-2.5' : 'p-3'} ${
                canPlay ? 'pointer-events-auto bg-black/60 hover:bg-black/80' : 'bg-black/30'
              }`}
              aria-label={zh('播放', 'Play')}
              title={zh('播放', 'Play')}
            >
              <svg
                xmlns="http://www.w3.org/2000/svg"
                viewBox="0 0 24 24"
                fill="currentColor"
                className={portrait ? 'h-9 w-9' : 'h-10 w-10'}
              >
                <path d="M8 5v14l11-7z" />
              </svg>
            </button>
          </div>
          <div
            className="absolute left-2 top-2 z-10 flex items-center gap-1"
            onMouseLeave={() => {
              setFavoriteRatingEditing(false)
              setFavoriteRatingPreview(null)
            }}
            onBlur={(event) => {
              if (event.currentTarget.contains(event.relatedTarget)) return
              setFavoriteRatingEditing(false)
              setFavoriteRatingPreview(null)
            }}
          >
            <Tooltip
              title={
                favoriteRatingError ||
                (favoriteRatingPreview === 0
                  ? zh('清空喜爱度', 'Clear favorite rating')
                  : hasFavoriteRatingTooltipValue
                    ? zh(
                        `喜爱度：${favoriteRatingTooltipValue.toFixed(1)} 分`,
                        `Favorite rating: ${favoriteRatingTooltipValue.toFixed(1)}`
                      )
                    : zh('设置喜爱度评分', 'Set favorite rating'))
              }
              placement="top"
              arrow
            >
              <span
                role="group"
                aria-label={zh('喜爱度评分', 'Favorite rating')}
                className={`flex items-center rounded-full bg-black/70 py-0.5 shadow-lg shadow-black/50 transition-opacity ${portrait ? 'px-1' : 'px-1.5'} ${
                  favoriteRatingSaving
                    ? 'opacity-60'
                    : favoriteRating > 0
                      ? 'opacity-100'
                      : 'card-hover-focus-visible opacity-0 group-hover:opacity-100'
                }`}
              >
                <span
                  className="flex overflow-hidden transition-[width] duration-150"
                  style={{ width: favoriteRatingWidth * (favoriteRatingIconSize / 21) }}
                >
                  <Rating
                    name={`jav-favorite-rating-${item?.id || code || 'unknown'}`}
                    value={favoriteRating}
                    precision={0.5}
                    size="small"
                    icon={<FavoriteRoundedIcon fontSize="inherit" />}
                    emptyIcon={<FavoriteBorderRoundedIcon fontSize="inherit" />}
                    disabled={favoriteRatingSaving || !item?.id}
                    onChange={handleFavoriteRatingChange}
                    onClick={(event) => event.stopPropagation()}
                    onMouseDown={(event) => event.stopPropagation()}
                    onMouseEnter={() => setFavoriteRatingEditing(true)}
                    onFocus={() => setFavoriteRatingEditing(true)}
                    onChangeActive={(_, value) =>
                      setFavoriteRatingPreview(value >= 0.5 ? value : null)
                    }
                    sx={{
                      flexShrink: 0,
                      color: '#fbbf24',
                      fontSize: favoriteRatingIconSize,
                      '& .MuiRating-iconEmpty': {
                        color: 'rgba(255,255,255,0.85)',
                      },
                    }}
                  />
                </span>
                {favoriteRatingEditing && favoriteRating > 0 ? (
                  <button
                    type="button"
                    className={`ml-1 flex shrink-0 items-center justify-center rounded-full text-white transition hover:bg-white/20 ${portrait ? 'h-4 w-4' : 'h-5 w-5'}`}
                    disabled={favoriteRatingSaving || !item?.id}
                    aria-label={zh('清除喜爱度评分', 'Clear favorite rating')}
                    onMouseEnter={() => setFavoriteRatingPreview(0)}
                    onMouseLeave={() => setFavoriteRatingPreview(null)}
                    onMouseDown={(event) => event.stopPropagation()}
                    onClick={(event) => handleFavoriteRatingChange(event, 0)}
                  >
                    <RemoveCircleOutlineRoundedIcon sx={{ fontSize: portrait ? 12 : 15 }} />
                  </button>
                ) : null}
                {favoriteRating > 0 && !favoriteRatingEditing ? (
                  <span
                    className={`ml-1 shrink-0 font-semibold tabular-nums leading-none text-white ${portrait ? 'text-[11px]' : 'text-xs'}`}
                  >
                    {favoriteRating.toFixed(1)}
                  </span>
                ) : null}
              </span>
            </Tooltip>
            {selectable ? (
              <button
                type="button"
                title={checked ? zh('取消选中', 'Deselect') : zh('选中', 'Select')}
                role="checkbox"
                aria-checked={checked}
                aria-label={zh(`选择 ${code || item.title}`, `Select ${code || item.title}`)}
                disabled={selectionDisabled}
                onKeyDown={(event) => {
                  if (event.key === ' ' || event.key === 'Enter') event.stopPropagation()
                }}
                onClick={(event) => {
                  event.stopPropagation()
                  onToggleSelect(item)
                }}
                className={`jav-card-cover-action card-hover-focus-visible flex ${coverSmallButtonSizeClassName} shrink-0 items-center justify-center rounded-full bg-black/65 shadow-lg shadow-black/40 transition hover:bg-black/80 disabled:cursor-not-allowed disabled:opacity-60 [@media(hover:none)]:opacity-100 ${
                  checked
                    ? 'text-sky-300 opacity-100'
                    : 'text-white opacity-0 group-hover:opacity-100'
                }`}
              >
                {checked ? (
                  <CheckBoxRoundedIcon sx={{ fontSize: portrait ? 16 : 18 }} />
                ) : (
                  <CheckBoxOutlineBlankRoundedIcon sx={{ fontSize: portrait ? 16 : 18 }} />
                )}
              </button>
            ) : null}
          </div>
          {externalLinks.length > 0 ? (
            <div className="jav-card-cover-action card-hover-focus-visible group/external-links absolute bottom-2 left-2 z-10 flex items-center opacity-0 transition-opacity group-hover:opacity-100">
              {/* 折叠式：平时只占一个格子，悬停/聚焦时向上浮层展开全部站点，
                  避免横版卡片底部被一排站点图标铺满。 */}
              <button
                type="button"
                aria-label={zh('外部链接', 'External links')}
                className={`flex ${coverButtonSizeClassName} items-center justify-center rounded-full bg-black/70 text-white shadow-lg shadow-black/60 transition hover:bg-black/85`}
              >
                <LinkRoundedIcon sx={{ fontSize: 16 }} />
              </button>
              <div className="pointer-events-none invisible absolute bottom-full left-0 flex w-max max-w-full flex-wrap items-center gap-1 pb-2 group-focus-within/external-links:pointer-events-auto group-focus-within/external-links:visible group-hover/external-links:pointer-events-auto group-hover/external-links:visible">
                {externalLinks.map((site) => (
                  <Tooltip
                    key={site.key}
                    title={zh(`在 ${site.name} 中打开`, `Open in ${site.name}`)}
                    placement="top"
                    arrow
                  >
                    <a
                      href={site.href}
                      target="_blank"
                      rel="noopener noreferrer"
                      className={`flex ${coverSmallButtonSizeClassName} shrink-0 items-center justify-center rounded-full bg-black/70 shadow-lg shadow-black/60 transition hover:bg-black/85`}
                      aria-label={zh(`在 ${site.name} 中打开`, `Open in ${site.name}`)}
                      onClick={(event) => handleExternalLinkClick(event, site)}
                    >
                      <img
                        src={site.icon}
                        alt={site.name}
                        className={`object-contain ${portrait ? (site.key === 'javmenu' ? 'h-4 w-4' : 'h-3.5 w-3.5') : site.key === 'javmenu' ? 'h-5 w-5' : 'h-4 w-4'} ${site.loading ? 'animate-pulse' : ''}`}
                        loading="lazy"
                      />
                    </a>
                  </Tooltip>
                ))}
              </div>
            </div>
          ) : null}
          {/* 本地新增：hideActions 可隐藏封面上的编辑/标签/收藏按钮组 */}
          {!hideActions ? (
            <>
              <Tooltip title={zh('编辑 JAV 信息', 'Edit JAV info')}>
                <button
                  type="button"
                  className={`jav-card-cover-action card-modal-trigger card-hover-focus-visible absolute top-2 z-10 flex ${coverButtonSizeClassName} items-center justify-center rounded-full bg-black/65 text-white opacity-0 shadow-lg shadow-black/40 transition hover:bg-black/80 group-hover:opacity-100 [@media(hover:none)]:opacity-100 ${portrait ? 'jav-card-portrait-cover-action jav-card-cover-edit right-[4.5rem]' : 'right-[5.5rem]'}`}
                  aria-label={zh('编辑 JAV', 'Edit JAV')}
                  onClick={handleOpenEditor}
                >
                  <MovieEdit sx={{ fontSize: portrait ? 16 : 18 }} />
                </button>
              </Tooltip>
              <button
                type="button"
                className={`jav-card-cover-action card-modal-trigger card-hover-focus-visible absolute top-2 z-10 flex ${coverButtonSizeClassName} items-center justify-center rounded-full bg-black/65 text-white opacity-0 shadow-lg shadow-black/40 transition hover:bg-black/80 group-hover:opacity-100 ${portrait ? 'jav-card-portrait-cover-action jav-card-cover-tags right-10' : 'right-12'}`}
                title={zh('编辑自定义标签', 'Edit custom tags')}
                aria-label={zh('编辑自定义标签', 'Edit custom tags')}
                onClick={handleOpenCustomTags}
              >
                <LocalOfferOutlinedIcon sx={{ fontSize: portrait ? 16 : 18 }} />
              </button>
              <button
                type="button"
                className={`jav-card-cover-action card-modal-trigger card-hover-focus-visible absolute right-2 top-2 z-10 flex ${portrait ? 'jav-card-portrait-cover-action' : ''} ${coverButtonSizeClassName} items-center justify-center rounded-full shadow-lg shadow-black/40 transition ${
                  favoriteCount > 0
                    ? 'bg-amber-400 text-amber-950 hover:bg-amber-300'
                    : 'bg-black/65 text-white opacity-0 hover:bg-black/80 group-hover:opacity-100'
                }`}
                title={zh('加入作品收藏夹', 'Add to JAV favorite groups')}
                aria-label={zh('加入作品收藏夹', 'Add to JAV favorite groups')}
                onClick={handleOpenJavFavorites}
              >
                {favoriteCount > 0 ? (
                  <StarRoundedIcon sx={{ fontSize: portrait ? 16 : 18 }} />
                ) : (
                  <StarBorderRoundedIcon sx={{ fontSize: portrait ? 16 : 18 }} />
                )}
              </button>
            </>
          ) : null}
          {cover || canViewScreenshots ? (
            <div
              className={`jav-card-cover-action card-hover-focus-visible absolute bottom-2 right-2 z-10 flex items-center opacity-0 transition-opacity group-hover:opacity-100 ${portrait ? 'gap-1' : 'gap-2'}`}
            >
              {portrait && cover && item?.id ? (
                <button
                  type="button"
                  onClick={() => setCoverCropEditorOpen(true)}
                  title={zh('调整封面', 'Adjust cover')}
                  aria-label={zh('调整封面', 'Adjust cover')}
                  className={`card-modal-trigger flex ${coverButtonSizeClassName} items-center justify-center rounded-full bg-black/70 text-white shadow-lg shadow-black/60 hover:bg-black/85`}
                >
                  <CropRoundedIcon sx={{ fontSize: 16 }} />
                </button>
              ) : null}
              {cover ? (
                <button
                  type="button"
                  onClick={handleOpenCoverPreview}
                  title={zh('查看封面', 'View cover')}
                  aria-label={zh('查看封面', 'View cover')}
                  className={`card-modal-trigger flex ${coverButtonSizeClassName} items-center justify-center rounded-full bg-black/70 text-white shadow-lg shadow-black/60 hover:bg-black/85`}
                >
                  <SearchIcon
                    className={`text-white ${portrait ? 'h-4 w-4' : 'h-5 w-5'}`}
                    fontSize="inherit"
                  />
                </button>
              ) : null}
              <ScreenshotButton
                onOpen={(anchor) => setScreenshots({ anchor })}
                disabled={!canViewScreenshots}
                className={`card-modal-trigger flex ${coverButtonSizeClassName} items-center justify-center rounded-full text-white shadow-lg shadow-black/60 ${
                  canViewScreenshots
                    ? 'bg-black/70 hover:bg-black/85'
                    : 'cursor-not-allowed bg-black/30'
                }`}
              >
                <PhotoLibraryOutlinedIcon
                  className={`text-white ${portrait ? 'h-4 w-4' : 'h-5 w-5'}`}
                  fontSize="inherit"
                />
              </ScreenshotButton>
              {/* 本地新增：用系统默认程序打开视频文件 */}
              {handleOpenFile ? (
                <Tooltip title={openFileLabel || zh('用默认程序打开', 'Open with default app')}>
                  <button
                    type="button"
                    onClick={handleOpenFile}
                    aria-label={openFileLabel || zh('用默认程序打开', 'Open with default app')}
                    className={`card-modal-trigger flex ${coverButtonSizeClassName} items-center justify-center rounded-full bg-black/70 text-white shadow-lg shadow-black/60 hover:bg-black/85`}
                  >
                    <OpenInNewIcon
                      className={`text-white ${portrait ? 'h-4 w-4' : 'h-5 w-5'}`}
                      fontSize="inherit"
                    />
                  </button>
                </Tooltip>
              ) : null}
              {/* 本地新增：相似推荐（同演员/同系列/同片商/同标签） */}
              {item?.id ? (
                <Tooltip title={zh('相似推荐', 'Similar recommendations')}>
                  <button
                    type="button"
                    onClick={handleToggleSimilar}
                    onMouseEnter={clearSimilarCloseTimer}
                    onMouseLeave={scheduleSimilarClose}
                    aria-label={zh('相似推荐', 'Similar recommendations')}
                    className={`card-modal-trigger flex ${coverButtonSizeClassName} items-center justify-center rounded-full bg-black/70 text-white shadow-lg shadow-black/60 hover:bg-black/85`}
                  >
                    <AutoAwesomeRoundedIcon
                      className={`text-white ${portrait ? 'h-4 w-4' : 'h-5 w-5'}`}
                      fontSize="inherit"
                    />
                  </button>
                </Tooltip>
              ) : null}
            </div>
          ) : null}
        </div>
        <div className={`flex flex-1 flex-col gap-2 py-3 ${portrait ? 'px-2' : 'px-3'}`}>
          <div
            className={`leading-tight ${portrait ? 'text-[13px]' : 'text-sm'}`}
            title={titleText}
            style={titleClampStyle}
          >
            {codeText || item?.is_uncensored === true || videoCount > 1 ? (
              <>
                <span className="inline-flex items-center gap-1 align-baseline">
                  {codeText ? (
                    <span className="font-semibold text-gray-800 [text-box:trim-both_cap_alphabetic] dark:text-ui-text">
                      {codeText}
                    </span>
                  ) : null}
                  {item?.is_uncensored === true ? <UncensoredBadge portrait={portrait} /> : null}
                  {videoCount > 1 ? (
                    <span
                      role="img"
                      aria-label={zh(`${videoCount} 个视频`, `${videoCount} videos`)}
                      title={zh(`${videoCount} 个视频`, `${videoCount} videos`)}
                      className="inline-flex items-center gap-0.5 whitespace-nowrap rounded bg-slate-700 px-1 py-0.5 text-[10px] font-medium leading-none text-white"
                    >
                      <SmartDisplayOutlinedIcon sx={{ fontSize: 12 }} />
                      <span aria-hidden="true" className="[text-box:trim-both_cap_alphabetic]">
                        {videoCount}
                      </span>
                    </span>
                  ) : null}
                </span>{' '}
              </>
            ) : null}
            <span className="font-medium text-gray-800 dark:text-ui-text">{mainTitle}</span>
          </div>
          <div
            className={`flex min-w-0 items-center text-gray-600 dark:text-ui-secondary ${metadataTextClassName} ${portrait ? 'jav-card-portrait-timing -my-0.5' : 'gap-2'}`}
          >
            <div
              className={`flex min-w-0 flex-1 items-center ${portrait ? 'flex-wrap gap-x-1.5' : 'gap-x-3 overflow-hidden'}`}
            >
              <span
                className={`inline-flex shrink-0 items-center ${portrait ? 'gap-px' : 'gap-1'}`}
              >
                <Tooltip title={zh('发行日期', 'Release date')} arrow>
                  <span className="inline-flex">
                    <ReleaseIcon compact={portrait} />
                  </span>
                </Tooltip>
                <span>{releaseText}</span>
              </span>
              <span
                className={`inline-flex shrink-0 items-center ${portrait ? 'gap-px' : 'gap-1'}`}
              >
                <Tooltip title={zh('时长', 'Duration')} arrow>
                  <span className="inline-flex">
                    <DurationIcon compact={portrait} />
                  </span>
                </Tooltip>
                <span title={fullDurationText}>
                  {portrait ? compactDurationText : fullDurationText}
                </span>
              </span>
              {/* JavLibrary 评分：10 分制，抓不到的作品不显示，避免出现一排「—」。 */}
              {hasJlRating ? (
                <span
                  className={`inline-flex shrink-0 items-center ${portrait ? 'gap-px' : 'gap-1'} font-medium text-amber-600 dark:text-amber-400`}
                >
                  <Tooltip
                    title={zh(
                      `JavLibrary 评分 ${jlRating.toFixed(1)} / 10`,
                      `JavLibrary rating ${jlRating.toFixed(1)} / 10`
                    )}
                    arrow
                  >
                    <span className="inline-flex">
                      <RatingIcon compact={portrait} />
                    </span>
                  </Tooltip>
                  <span>{jlRating.toFixed(1)}</span>
                </span>
              ) : null}
              {!portrait ? studioMetadata : null}
            </div>
            <WatchTimeIcons
              watchedMs={item?.watched_ms}
              entityType="javs"
              entityId={item?.id}
              compact={portrait}
            />
          </div>
          {(portrait && showStudio) || showSeries ? (
            <div
              className={`flex min-w-0 items-center text-gray-600 dark:text-ui-secondary ${metadataTextClassName} ${portrait ? '-my-0.5 gap-2' : 'gap-3'}`}
            >
              {portrait ? studioMetadata : null}
              {showSeries ? (
                <div
                  className={`flex min-w-0 items-center ${portrait ? 'flex-1 gap-0.5' : 'gap-1'}`}
                >
                  <Tooltip title={zh('系列', 'Series')} arrow>
                    <span className="inline-flex shrink-0">
                      <CollectionsBookmarkOutlinedIcon
                        sx={{ fontSize: portrait ? 12 : 14 }}
                        className="shrink-0 text-emerald-600 dark:text-emerald-300"
                      />
                    </span>
                  </Tooltip>
                  <a
                    href={buildSeriesFilterHref(preferredSeries)}
                    title={seriesText}
                    className={`min-w-0 text-left ${portrait ? 'truncate leading-4' : 'whitespace-normal break-words leading-snug'} ${
                      canFilterSeries
                        ? 'cursor-pointer hover:text-ui-primary-hover hover:underline dark:hover:text-blue-300'
                        : ''
                    }`}
                    onClick={(event) =>
                      handleFilterLinkClick(event, () => {
                        if (canFilterSeries) onSeriesClick(preferredSeries)
                      })
                    }
                    onMouseEnter={(event) => handleSeriesHoverStart(preferredSeries, event)}
                    onMouseLeave={scheduleHoverClose}
                  >
                    {seriesText}
                  </a>
                </div>
              ) : null}
            </div>
          ) : null}
          <Popper
            open={Boolean(previewStudio && studioHoverAnchorEl)}
            anchorEl={studioHoverAnchorEl}
            placement="right-start"
            className="z-[1400]"
            modifiers={[
              {
                name: 'offset',
                options: {
                  offset: [10, 0],
                },
              },
            ]}
          >
            <div
              className="w-[320px]"
              onMouseEnter={clearHoverCloseTimer}
              onMouseLeave={scheduleHoverClose}
            >
              {previewStudio ? (
                <StudioCard
                  item={previewStudio}
                  href={buildStudioFilterHref(previewStudio)}
                  onSelectStudio={(studio) => onStudioClick?.(studio)}
                  onSelectSeries={(series) => onSeriesClick?.(series)}
                  onSelectPrefix={(prefix) => onPrefixClick?.(prefix)}
                  onOpenFavorites={onOpenStudioFavorites}
                  buildSeriesUrl={buildSeriesFilterHref}
                  onOpenSeriesFavorites={onOpenSeriesFavorites}
                />
              ) : null}
            </div>
          </Popper>
          <Popper
            open={Boolean(previewSeries && seriesHoverAnchorEl)}
            anchorEl={seriesHoverAnchorEl}
            placement="right-start"
            className="z-[1400]"
            modifiers={[
              {
                name: 'offset',
                options: {
                  offset: [10, 0],
                },
              },
            ]}
          >
            <div
              className="w-[260px]"
              onMouseEnter={clearHoverCloseTimer}
              onMouseLeave={scheduleHoverClose}
            >
              {previewSeries ? (
                <SeriesCard
                  item={previewSeries}
                  onOpenEditor={handleOpenSeriesEditor}
                  href={buildSeriesFilterHref(previewSeries)}
                  onSelectSeries={(series) => onSeriesClick?.(series)}
                  onSelectStudio={(studio) => onStudioClick?.(studio)}
                  onOpenFavorites={onOpenSeriesFavorites}
                />
              ) : null}
            </div>
          </Popper>
          {!hideIdols && Array.isArray(item?.idols) && item.idols.length > 0 && (
            <>
              <IdolTagList
                compact={portrait}
                idols={item.idols}
                maxRows={idolTagMaxRows}
                preferChineseName={preferChineseName}
                buildIdolFilterHref={buildIdolFilterHref}
                onIdolClick={onIdolClick}
                onFilterLinkClick={handleFilterLinkClick}
                onIdolHoverStart={handleIdolHoverStart}
                onIdolHoverEnd={scheduleHoverClose}
              />
              <Popper
                open={Boolean(previewIdol && idolHoverAnchorEl)}
                anchorEl={idolHoverAnchorEl}
                placement="right-start"
                className="z-[1400]"
                modifiers={[
                  {
                    name: 'offset',
                    options: {
                      offset: [10, 0],
                    },
                  },
                ]}
              >
                <div
                  className="w-[220px]"
                  onMouseEnter={clearHoverCloseTimer}
                  onMouseLeave={scheduleHoverClose}
                >
                  {previewIdol ? (
                    <IdolCard
                      item={previewIdol}
                      onSelectIdol={(idol) => onIdolClick?.(idol)}
                      onOpenFavorites={onOpenFavorites}
                      onOpenCoverEditor={handleOpenIdolCoverEditor}
                      onOpenEditor={handleOpenIdolEditor}
                      href={buildIdolFilterHref(previewIdol)}
                      coverAspectPercent={coverAspectPercent}
                      showWorkCount={showIdolWorkCount}
                      preferChineseName={preferChineseName}
                    />
                  ) : null}
                </div>
              </Popper>
            </>
          )}
          <Popper
            open={Boolean(similarAnchorEl)}
            anchorEl={similarAnchorEl}
            placement="left-end"
            className="z-[1400]"
            modifiers={[
              {
                name: 'offset',
                options: {
                  offset: [0, 8],
                },
              },
            ]}
          >
            <ClickAwayListener onClickAway={() => setSimilarAnchorEl(null)}>
              <div
                className="w-[380px] rounded-lg border border-gray-200 bg-white p-2 shadow-xl"
                onMouseEnter={clearSimilarCloseTimer}
                onMouseLeave={scheduleSimilarClose}
              >
                <div className="mb-1 flex items-center justify-between gap-2 px-1">
                  <span className="shrink-0 text-xs font-semibold text-gray-600">
                    {zh('相似推荐', 'Similar recommendations')}
                  </span>
                  <span className="flex shrink-0 items-center gap-1.5 whitespace-nowrap text-[11px] text-gray-400">
                    {/* 本地新增：直接在这里切换推荐是否包含已在本地库的作品，
                        与顶栏的「含本地」是同一个开关（共享 localStorage）。 */}
                    <label
                      className="flex cursor-pointer select-none items-center gap-0.5 text-gray-500"
                      title={zh(
                        '推荐内容是否包含已在本地仓库的作品',
                        'Include items already in the local library'
                      )}
                    >
                      <input
                        type="checkbox"
                        className="h-3 w-3 cursor-pointer accent-blue-600"
                        checked={Boolean(similarIncludeLocal)}
                        onChange={(event) => setSimilarIncludeLocal(event.target.checked)}
                        aria-label={zh('包含本地已有', 'Include local items')}
                      />
                      {zh('含本地', 'Include local')}
                    </label>
                    {similarPage > 0 ? (
                      <button
                        type="button"
                        className="flex items-center gap-0.5 text-blue-600 hover:underline disabled:opacity-50"
                        disabled={similarLoading}
                        onClick={() => setSimilarPage(0)}
                      >
                        <RestartAltRoundedIcon sx={{ fontSize: 13 }} />
                        {zh('还原', 'Reset')}
                      </button>
                    ) : null}
                    <button
                      type="button"
                      className="flex items-center gap-0.5 text-blue-600 hover:underline disabled:opacity-50"
                      disabled={similarLoading || similarPageCount <= 1}
                      onClick={handleNextSimilarBatch}
                    >
                      <RefreshRoundedIcon sx={{ fontSize: 13 }} />
                      {zh('刷新', 'Refresh')}
                    </button>
                    {similarPageCount > 1 ? (
                      <span className="tabular-nums">
                        {similarPage + 1}/{similarPageCount}
                      </span>
                    ) : null}
                  </span>
                </div>
                {similarNote ? (
                  <div className="mb-1 px-1 text-[11px] leading-4 text-amber-600">
                    {similarNote}
                  </div>
                ) : null}
                {similarLoading ? (
                  <div className="px-1 py-3 text-center text-xs text-gray-500">
                    {zh('正在加载推荐…', 'Loading recommendations…')}
                  </div>
                ) : similarError ? (
                  <div className="px-1 py-3 text-center text-xs text-red-500">{similarError}</div>
                ) : similarDisplayItems.length > 0 ? (
                  <div className="flex flex-col">
                    {similarDisplayItems.map((row, rowIndex) => {
                      const encodedCode = row.code ? encodeURIComponent(row.code.trim()) : ''
                      const javdbHref = encodedCode
                        ? `https://javdb.com/search?q=${encodedCode}&f=all`
                        : ''
                      const javlibraryHref = encodedCode
                        ? `https://www.javlibrary.com/cn/vl_searchbyid.php?keyword=${encodedCode}`
                        : ''
                      const storedJlRating =
                        Number(row.jl_rating) > 0 ? Number(row.jl_rating) : null
                      const cachedJlRating = similarJlRatings[normalizeRatingCode(row.code)]
                      const jlRating = storedJlRating ?? cachedJlRating
                      const hasJlRating = Number.isFinite(jlRating) && jlRating !== null
                      const displayRating = hasJlRating
                        ? jlRating
                        : Number(row.rating) > 0
                          ? Number(row.rating)
                          : 0
                      const hasItem = Number(row.id) > 0
                      const isExternal = Boolean(row.external)
                      const externalCover = String(row.cover_url || '')
                      const proxiedCover =
                        externalCover && !isExternal
                          ? `/javrelated/cover?url=${encodeURIComponent(externalCover)}`
                          : ''
                      const localCover = `/jav/${encodeURIComponent(row.code)}/cover`
                      const coverSrc = isExternal ? externalCover : proxiedCover || localCover
                      const coverFallback = isExternal ? '' : localCover
                      const openSimilarRow = async () => {
                        setSimilarAnchorEl(null)
                        if (hasItem) {
                          openJavDetail?.({ id: row.id }, { cache: false })
                          return
                        }
                        if (!row.code) {
                          if (javdbHref) {
                            window.open(javdbHref, '_blank', 'noopener,noreferrer')
                          }
                          return
                        }
                        try {
                          const resolved = await resolveJavByCode({
                            code: row.code,
                            title: row.title,
                            zh_title: row.zh_title,
                            rating: row.rating,
                            cover_url: externalCover,
                          })
                          const resolvedID = Number(resolved?.id)
                          if (resolvedID > 0) {
                            openJavDetail?.({ id: resolvedID }, { cache: false })
                            return
                          }
                        } catch {
                          // Fall back to the external page when the local record cannot be created.
                        }
                        if (javdbHref) {
                          window.open(javdbHref, '_blank', 'noopener,noreferrer')
                        }
                      }
                      return (
                        <div
                          key={`${row.id || row.code || 'row'}-${rowIndex}`}
                          role="button"
                          tabIndex={0}
                          className="card-modal-trigger group/related-row flex w-full cursor-pointer items-center gap-2 rounded-md p-1.5 text-left transition hover:bg-gray-50"
                          onClick={openSimilarRow}
                          onKeyDown={(event) => {
                            if (event.key !== 'Enter' && event.key !== ' ') return
                            event.preventDefault()
                            openSimilarRow()
                          }}
                        >
                          {row.code && coverSrc ? (
                            <img
                              src={coverSrc}
                              alt={row.code}
                              loading="lazy"
                              referrerPolicy="no-referrer"
                              onError={(event) => {
                                const image = event.currentTarget
                                if (image.dataset.coverFallback === '1' || !coverFallback) return
                                image.dataset.coverFallback = '1'
                                image.src = coverFallback
                              }}
                              className="h-[62px] w-[44px] shrink-0 rounded object-cover object-top"
                            />
                          ) : (
                            <div className="flex h-[62px] w-[44px] shrink-0 items-center justify-center rounded bg-gray-100 text-[10px] text-gray-500">
                              {zh('无封面', 'No cover')}
                            </div>
                          )}
                          <div className="min-w-0 flex-1">
                            <div className="truncate text-xs font-semibold text-gray-800">
                              {row.code || zh('未知番号', 'Unknown code')}
                            </div>
                            <div
                              className="text-[11px] leading-4 text-gray-600"
                              style={{
                                display: '-webkit-box',
                                WebkitBoxOrient: 'vertical',
                                WebkitLineClamp: 2,
                                overflow: 'hidden',
                              }}
                            >
                              {getJavDisplayTitle(row, translateTitle)}
                            </div>
                            {/* 只展示演员作为匹配原因。片商来源集中在同一
                                片商名下（如 SOD Create），标签也往往相同，
                                两条占了两行却几乎不提供区分度，纯占空间。 */}
                            {Array.isArray(row?.reasons) &&
                            row.reasons.some((reason) => reason?.kind === 'idol') ? (
                              <div className="mt-0.5 flex flex-wrap items-center gap-1">
                                {row.reasons
                                  .filter((reason) => reason?.kind === 'idol')
                                  .slice(0, 2)
                                  .map((reason, reasonIndex) => {
                                    const label = String(reason?.name || '').trim()
                                    if (!label) return null
                                    return (
                                      <span
                                        key={`idol-${label}-${reasonIndex}`}
                                        className="max-w-full truncate rounded bg-blue-50 px-1 py-px text-[10px] leading-4 text-blue-700 dark:bg-blue-950 dark:text-blue-300"
                                        title={zh(`演员 ${label}`, `Idol ${label}`)}
                                      >
                                        {label}
                                      </span>
                                    )
                                  })}
                              </div>
                            ) : null}
                          </div>
                          {javdbHref || javlibraryHref ? (
                            // 平时隐藏站点图标，把宽度让给标题；悬停或键盘聚焦时才出现。
                            // 面板宽度有限，两个常显图标会把标题挤成三四个字。
                            <span className="flex shrink-0 items-center gap-1 opacity-0 transition-opacity group-focus-within/related-row:opacity-100 group-hover/related-row:opacity-100">
                              {javdbHref ? (
                                <a
                                  href={javdbHref}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  title={zh('在 JavDB 中打开', 'Open in JavDB')}
                                  aria-label={zh('在 JavDB 中打开', 'Open in JavDB')}
                                  className="flex h-6 w-6 items-center justify-center rounded hover:bg-gray-200"
                                  onClick={(event) => event.stopPropagation()}
                                  onKeyDown={(event) => event.stopPropagation()}
                                >
                                  <img
                                    src="/ico/javdb.png"
                                    alt="JavDB"
                                    className="h-4 w-4"
                                    loading="lazy"
                                  />
                                </a>
                              ) : null}
                              {javlibraryHref ? (
                                <a
                                  href={javlibraryHref}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  title={zh('在 JavLibrary 中打开', 'Open in JavLibrary')}
                                  aria-label={zh('在 JavLibrary 中打开', 'Open in JavLibrary')}
                                  className="flex h-6 w-6 items-center justify-center rounded hover:bg-gray-200"
                                  onClick={(event) => event.stopPropagation()}
                                  onKeyDown={(event) => event.stopPropagation()}
                                >
                                  <img
                                    src="/ico/javlibrary.ico"
                                    alt="JavLibrary"
                                    className="h-4 w-4"
                                    loading="lazy"
                                  />
                                </a>
                              ) : null}
                            </span>
                          ) : null}
                          <span
                            className="flex shrink-0 items-center gap-0.5 text-xs font-semibold text-amber-600"
                            title={
                              hasJlRating
                                ? zh(
                                    `JavLibrary 评分 ${jlRating.toFixed(1)} / 10`,
                                    `JavLibrary rating ${jlRating.toFixed(1)} / 10`
                                  )
                                : zh(
                                    `JavDB 评分 ${displayRating > 0 ? displayRating.toFixed(1) : '—'} / 5`,
                                    `JavDB rating ${displayRating > 0 ? displayRating.toFixed(1) : '—'} / 5`
                                  )
                            }
                          >
                            <StarRoundedIcon sx={{ fontSize: 14 }} />
                            {/* JavLibrary scores are out of 10, JavDB out of 5. */}
                            {displayRating > 0 ? displayRating.toFixed(1) : '—'}
                            <span className="text-[9px] font-normal text-gray-400">
                              {hasJlRating ? '/10 JL' : '/5'}
                            </span>
                          </span>
                        </div>
                      )
                    })}
                  </div>
                ) : (
                  <div className="px-1 py-3 text-center text-xs text-gray-500">
                    {zh('暂无相似资源', 'No similar items')}
                  </div>
                )}
              </div>
            </ClickAwayListener>
          </Popper>
          {!hideTags && tags.length > 0 && (
            <JavTagList
              highSaturation={highSaturationTags}
              compact={portrait}
              tags={tags}
              maxRows={tagMaxRows}
              buildTagFilterHref={buildTagFilterHref}
              onTagClick={onTagClick}
              onFilterLinkClick={handleFilterLinkClick}
            />
          )}
          {/* 本地新增：编辑与视频管理（同类合并入口） */}
          {!hideActions ? (
            <div className={`flex flex-wrap items-center gap-2 ${portrait ? 'mt-auto' : ''}`}>
              <div className={`flex items-center ${portrait ? '-my-0.5 gap-1' : 'gap-2'}`}>
                <Tooltip title={zh('编辑 JAV', 'Edit JAV')}>
                  <IconButton
                    size="small"
                    onClick={handleOpenEditor}
                    aria-label={zh('编辑 JAV', 'Edit JAV')}
                    className={portrait ? undefined : 'h-6 w-6'}
                    sx={
                      portrait ? { width: 22, height: 22, padding: '2px', fontSize: 16 } : undefined
                    }
                  >
                    <MovieEdit fontSize="inherit" />
                  </IconButton>
                </Tooltip>
                <div className="flex items-center gap-0.5">
                  <Tooltip title={zh('视频管理', 'Manage videos')}>
                    <IconButton
                      size="small"
                      onClick={handleOpenVideoManager}
                      disabled={videoCount === 0}
                      aria-label={zh('视频管理', 'Manage videos')}
                      className={portrait ? undefined : 'h-6 w-6'}
                      sx={
                        portrait
                          ? { width: 22, height: 22, padding: '2px', fontSize: 16 }
                          : undefined
                      }
                    >
                      <VideoLibraryOutlinedIcon fontSize="inherit" />
                    </IconButton>
                  </Tooltip>
                  {videoCount > 1 ? (
                    <span className="text-xs text-gray-500 dark:text-ui-faint">({videoCount})</span>
                  ) : null}
                </div>
              </div>
            </div>
          ) : null}
        </div>
      </div>
      <JavItemEditors {...model} />
      {screenshots && (
        <JavScreenshotsModal
          anchor={screenshots.anchor}
          videos={item.videos}
          title={titleText}
          onClose={() => setScreenshots(null)}
          onPlayAtTime={onManageVideoPlayAtTime}
        />
      )}
      {coverCropEditorOpen ? (
        <JavCoverCropModal item={item} src={cover} onClose={() => setCoverCropEditorOpen(false)} />
      ) : null}
    </>
  )
}

export default memo(JavCard)
