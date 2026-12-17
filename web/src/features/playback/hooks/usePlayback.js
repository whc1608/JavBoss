import { useState, useCallback, useRef, useLayoutEffect } from 'react'
import { zh } from '@/utils/i18n'
import { pickPreviewSource, isLocalFileMissingError } from '@/features/playback/trailerPlayback'
import usePlaybackCapabilities from '@/features/playback/hooks/usePlaybackCapabilities'
import { canOpenAlternatePlayer } from '@/utils/playbackCapabilities'
import {
  openVideoFile,
  playVideoFile,
  revealVideoLocation,
  playVideoPlaylist,
} from '@/features/video/api'
import { getErrorMessage } from '@/utils/errors'
import { confirmLargePlaylist } from '@/features/playback/model'
import { fetchJavOnlineStream } from '@/features/jav/api'
import {
  clearTrailerSourceCache,
  getCachedTrailerSource,
  isTrailerSourceFailed,
  markTrailerSourceFailed,
  setCachedTrailerSource,
} from '@/features/playback/trailerSourceCache'
import {
  isPlayableOnlineSource,
  selectOnlineSource,
} from '@/features/playback/onlineSourceSelection'
import {
  isJavBossExtensionReady,
  isOnlineStreamBridgeReady,
  isOnlineStreamUserscriptReady,
  resolveOnlineStreamViaExtension,
  resolveOnlineStreamViaUserscript,
} from '@/utils/onlineStream'
import { useStore } from '@/store'

// Shared across mounts so the detail-page prefetch and the first click share
// one provider round trip instead of racing each other.
const trailerInflight = new Map()

export default function usePlayback({ showCenterToast, showToast }) {
  const [javVideoPickerOpen, setJavVideoPickerOpen] = useState(false)

  const [javVideoPickerItem, setJavVideoPickerItem] = useState(null)

  const [javVideoPickerAction, setJavVideoPickerAction] = useState('play')

  const [onlineVerificationUrl, setOnlineVerificationUrl] = useState('')

  const closeOnlineVerification = useCallback(() => {
    setOnlineVerificationUrl('')
  }, [])

  const [locationPickerOpen, setLocationPickerOpen] = useState(false)

  const [locationPickerVideo, setLocationPickerVideo] = useState(null)

  const [locationPickerChoices, setLocationPickerChoices] = useState([])

  const [locationPickerAction, setLocationPickerAction] = useState('play')

  const [playerPlaylist, setPlayerPlaylist] = useState([])
  const [playerIndex, setPlayerIndex] = useState(0)
  const [playerStartTime, setPlayerStartTime] = useState(null)
  const [playerOnline, setPlayerOnline] = useState(null)
  const playerVideo = playerPlaylist[playerIndex] || null
  const openBrowserPlaylist = useCallback((items, startTime = null) => {
    setPlayerOnline(null)
    setPlayerPlaylist(items)
    setPlayerIndex(0)
    setPlayerStartTime(startTime)
  }, [])
  const closePlayer = useCallback(() => {
    setPlayerPlaylist([])
    setPlayerOnline(null)
  }, [])
  const openOnlinePlayer = useCallback((video, online) => {
    setPlayerPlaylist([video])
    setPlayerIndex(0)
    setPlayerStartTime(null)
    setPlayerOnline(online)
  }, [])
  const selectPlayerVideo = useCallback(
    (index) => {
      if (!Number.isInteger(index) || index < 0 || index >= playerPlaylist.length) return
      setPlayerIndex(index)
      setPlayerStartTime(null)
    },
    [playerPlaylist.length]
  )

  const [screenshotsVideo, setScreenshotsVideo] = useState(null)

  const [screenshotsAllowSetCover, setScreenshotsAllowSetCover] = useState(true)

  const javVideoChoices = javVideoPickerItem?.videos || []

  const locationPickerItem = locationPickerVideo
    ? {
        code:
          locationPickerVideo.filename ||
          locationPickerVideo.path ||
          zh('选择文件位置', 'Choose file location'),
        title: zh('选择文件位置', 'Choose file location'),
      }
    : null

  const {
    browserPlaybackOnly,
    remoteAccess,
    clientMode,
    containerMode,
    desktopIntegrationEnabled,
    mpvEnabled,
    bulkPlaybackEnabled,
    defaultPlayer,
    alternatePlayer,
    alternatePlayerLabel,
  } = usePlaybackCapabilities()
  const ensurePlaylistAvailable = useCallback(
    (player = defaultPlayer) => {
      if (player === 'browser') return true
      if (
        (player === 'mpv' && mpvEnabled && (!containerMode || clientMode)) ||
        (player === 'system' && desktopIntegrationEnabled && !containerMode)
      ) {
        if (!remoteAccess || clientMode) return true
      }
      showCenterToast(
        zh(
          '当前环境无法使用所选播放器批量播放，请使用网页播放器或 client 模式',
          'Batch playback with this player is unavailable here. Use the web player or client mode.'
        )
      )
      return false
    },
    [
      defaultPlayer,
      mpvEnabled,
      containerMode,
      desktopIntegrationEnabled,
      remoteAccess,
      clientMode,
      showCenterToast,
    ]
  )

  const ensureOpenFileAvailable = useCallback(() => {
    if (canOpenAlternatePlayer({ containerMode, clientMode, alternatePlayer })) return true
    showCenterToast(
      zh(
        'Docker 模式不支持用默认程序打开文件，请使用网页播放器播放。',
        'Opening files with the default app is unavailable in Docker mode. Use the web player.'
      )
    )
    return false
  }, [containerMode, clientMode, alternatePlayer, showCenterToast])

  const ensureRevealAvailable = useCallback(() => {
    if (containerMode) {
      showCenterToast(
        zh(
          'Docker 模式不支持打开文件所在位置，请在宿主机中访问该目录。',
          'Revealing file locations is unavailable in Docker mode. Open the directory on the host.'
        )
      )
      return false
    }
    if (!remoteAccess) return true
    showCenterToast(
      zh(
        '通过局域网访问时无法打开文件所在位置',
        'Cannot reveal file locations when accessing over the local network'
      )
    )
    return false
  }, [containerMode, remoteAccess, showCenterToast])

  const getVideoDirPath = useCallback(
    (video) => String(video?.directory?.path || video?.directory_path || '').trim(),
    []
  )

  const getVideoRelPath = useCallback((video) => String(video?.path || '').trim(), [])

  const isVideoOpenable = useCallback(
    (video) => Boolean(getVideoDirPath(video) && getVideoRelPath(video)),
    [getVideoDirPath, getVideoRelPath]
  )

  const getVideoLocationChoices = useCallback(
    (video) => {
      const locations = Array.isArray(video?.locations) ? video.locations : []
      const choices = locations
        .map((location) => {
          const relPath = String(location?.relative_path || '').trim()
          const directory = location?.directory || location?.directory_ref || null
          const dirPath = String(directory?.path || location?.directory_path || '').trim()
          if (!relPath || !dirPath) return null
          return {
            ...video,
            id: video.id,
            location_id: location.id,
            path: relPath,
            directory,
            directory_path: dirPath,
            filename: location?.filename || relPath.split(/[\\/]/).pop() || video.filename,
          }
        })
        .filter(Boolean)
        .filter(isVideoOpenable)
      if (choices.length > 0) return choices
      return isVideoOpenable(video) ? [video] : []
    },
    [isVideoOpenable]
  )

  const openLocationPicker = useCallback((video, action, choices) => {
    setLocationPickerVideo(video)
    setLocationPickerAction(action)
    setLocationPickerChoices(Array.isArray(choices) ? choices : [])
    setLocationPickerOpen(true)
  }, [])

  const closeLocationPicker = useCallback(() => {
    setLocationPickerOpen(false)
    setLocationPickerVideo(null)
    setLocationPickerChoices([])
    setLocationPickerAction('play')
  }, [])

  const playVideoWith = useCallback(
    (video, player, item = null) => {
      if (!video) return
      if (player === 'browser') {
        openBrowserPlaylist([video])
        return
      }
      const payload = {
        id: video.id,
        locationId: video.location_id,
        title: video.filename,
        path: getVideoRelPath(video),
        dirPath: getVideoDirPath(video),
      }
      const useSystemPlayer = player === 'system'
      const action = useSystemPlayer ? openVideoFile : playVideoFile
      action(payload).catch((err) => {
        const message = getErrorMessage(err)
        if (item && isLocalFileMissingError(err)) {
          const fallback = window.confirm(
            zh(
              '本地影片文件不存在或已被移动，是否播放在线预告片？',
              'The local video file is missing. Play the online trailer instead?'
            )
          )
          if (fallback) {
            trailerPlayRef.current?.(item)
            return
          }
        }
        console.error(
          useSystemPlayer
            ? zh('打开文件失败', 'Failed to open file')
            : zh('播放文件失败', 'Failed to play file'),
          err
        )
        showCenterToast(message)
      })
    },
    [getVideoDirPath, getVideoRelPath, showCenterToast, openBrowserPlaylist]
  )

  const revealVideoFile = useCallback(
    (video) => {
      if (!ensureRevealAvailable()) return Promise.resolve()
      if (!video || !isVideoOpenable(video)) return Promise.resolve()
      return revealVideoLocation({
        path: getVideoRelPath(video),
        dirPath: getVideoDirPath(video),
      })
    },
    [ensureRevealAvailable, getVideoDirPath, getVideoRelPath, isVideoOpenable]
  )

  const playVideoFromTime = useCallback(
    (video, startTime) => {
      if (!video) return
      if (browserPlaybackOnly || defaultPlayer === 'browser') {
        openBrowserPlaylist([video], startTime || 0)
        return
      }
      playVideoFile({
        id: video.id,
        locationId: video.location_id,
        title: video.filename,
        path: getVideoRelPath(video),
        dirPath: getVideoDirPath(video),
        startTime,
      }).catch((err) => {
        console.error(zh('播放文件失败', 'Failed to play file'), err)
        showCenterToast(getErrorMessage(err))
      })
    },
    [
      browserPlaybackOnly,
      defaultPlayer,
      getVideoDirPath,
      getVideoRelPath,
      showCenterToast,
      openBrowserPlaylist,
    ]
  )

  const handleOpenPlayer = useCallback(
    (video, item = null) => {
      const choices = getVideoLocationChoices(video)
      if (choices.length > 1) {
        openLocationPicker(video, 'play', choices)
        return
      }
      playVideoWith(choices[0] || video, defaultPlayer, item)
    },
    [defaultPlayer, getVideoLocationChoices, openLocationPicker, playVideoWith]
  )

  const handleOpenAlternatePlayer = useCallback(
    (video) => {
      if (!ensureOpenFileAvailable()) return
      if (!alternatePlayer) return
      const choices = getVideoLocationChoices(video)
      if (choices.length > 1) {
        openLocationPicker(video, 'open', choices)
        return
      }
      playVideoWith(choices[0] || video, alternatePlayer)
    },
    [
      ensureOpenFileAvailable,
      alternatePlayer,
      getVideoLocationChoices,
      openLocationPicker,
      playVideoWith,
    ]
  )

  const handleRevealVideoFile = useCallback(
    (video) => {
      if (!ensureRevealAvailable()) return
      const choices = getVideoLocationChoices(video)
      if (choices.length > 1) {
        openLocationPicker(video, 'reveal', choices)
        return
      }
      revealVideoFile(choices[0] || video).catch((err) => {
        console.error(zh('打开所在位置失败', 'Failed to reveal file'), err)
        showCenterToast(getErrorMessage(err))
      })
    },
    [
      ensureRevealAvailable,
      getVideoLocationChoices,
      openLocationPicker,
      revealVideoFile,
      showCenterToast,
    ]
  )

  const closeJavVideoPicker = useCallback(() => {
    setJavVideoPickerOpen(false)
    setJavVideoPickerItem(null)
    setJavVideoPickerAction('play')
  }, [])

  const playVideos = useCallback(
    async (items, player = defaultPlayer) => {
      if (!ensurePlaylistAvailable(player)) return
      const list = Array.isArray(items) ? items : []
      const targets = list
        .map((video) => {
          const videoId = Number(video?.id)
          const locationId = Number(video?.location_id || 0)
          if (!Number.isFinite(videoId) || videoId <= 0) return null
          return {
            video_id: videoId,
            location_id: Number.isFinite(locationId) && locationId > 0 ? locationId : 0,
            title: video?.filename || `Video #${videoId}`,
          }
        })
        .filter(Boolean)
      if (targets.length !== list.length || targets.length === 0) {
        showCenterToast(
          zh(
            '无法播放：部分视频缺少文件信息',
            'Cannot play: some videos are missing file information'
          )
        )
        return
      }
      if (!confirmLargePlaylist(targets.length)) return

      if (player === 'browser') {
        openBrowserPlaylist(list)
        return true
      }
      const result = await playVideoPlaylist(targets, player)
      const count = Number(result?.count) || targets.length
      showToast(zh(`已将 ${count} 个视频加入播放列表`, `Added ${count} videos to the playlist`))
      return true
    },
    [defaultPlayer, ensurePlaylistAvailable, openBrowserPlaylist, showCenterToast, showToast]
  )

  const handleJavPlay = useCallback(
    (video, item) => {
      const videos = item?.videos || []
      if (videos.length > 1) {
        playVideos(videos).catch((err) => {
          showCenterToast(getErrorMessage(err))
        })
        return
      }
      const target = video || videos[0]
      if (target) {
        handleOpenPlayer(target, item)
      }
    },
    [playVideos, showCenterToast, handleOpenPlayer]
  )

  const trailerGenerationRef = useRef(0)
  const trailerPlayRef = useRef(null)

  // Resolve an online source once, shared by "online stream" and "trailer".
  // Full streams keep the sequential bridge-first order. Trailers run the
  // bridge and the backend in parallel, prefer an actual trailer, cache the
  // result, and skip providers that failed moments ago.
  const resolveOnlineSource = useCallback(
    async (item, { preferTrailer = false, allowRetryFailure = false } = {}) => {
      const javID = Number(item?.id)
      const code = String(item?.code || '').trim()
      if (!Number.isFinite(javID) || javID <= 0 || !code) {
        throw new Error(
          zh(
            '该条目缺少番号，无法匹配在线片源',
            'This item has no code, so no online stream can be matched'
          )
        )
      }

      if (!preferTrailer) {
        let source = null
        let bridgeError = null
        if (isJavBossExtensionReady()) {
          try {
            source = await resolveOnlineStreamViaExtension(code)
          } catch (err) {
            bridgeError = err
          }
        } else if (isOnlineStreamUserscriptReady()) {
          try {
            source = await resolveOnlineStreamViaUserscript(code)
          } catch (err) {
            bridgeError = err
          }
        }
        if (!isPlayableOnlineSource(source)) {
          try {
            source = await fetchJavOnlineStream(javID)
          } catch (err) {
            if (!bridgeError) throw err
          }
        }
        if (!isPlayableOnlineSource(source)) {
          throw bridgeError || new Error(zh('未找到可用的在线片源', 'No online stream was found'))
        }
        return { code, source }
      }

      const cacheKey = `${code.toLowerCase()}:${javID}`
      const cached = getCachedTrailerSource(cacheKey)
      if (cached) return { code, source: cached }

      const inflight = trailerInflight.get(cacheKey)
      if (inflight) {
        return { code, source: await inflight }
      }

      const buildTasks = () => {
        const tasks = []
        if (isJavBossExtensionReady() && !isTrailerSourceFailed(cacheKey, 'extension')) {
          tasks.push({
            key: 'extension',
            promise: resolveOnlineStreamViaExtension(code).catch((error) => {
              markTrailerSourceFailed(cacheKey, 'extension')
              throw error
            }),
          })
        } else if (
          isOnlineStreamUserscriptReady() &&
          !isTrailerSourceFailed(cacheKey, 'userscript')
        ) {
          tasks.push({
            key: 'userscript',
            promise: resolveOnlineStreamViaUserscript(code).catch((error) => {
              markTrailerSourceFailed(cacheKey, 'userscript')
              throw error
            }),
          })
        }
        if (!isTrailerSourceFailed(cacheKey, 'backend')) {
          tasks.push({
            key: 'backend',
            promise: fetchJavOnlineStream(javID).catch((error) => {
              markTrailerSourceFailed(cacheKey, 'backend')
              throw error
            }),
          })
        }
        return tasks
      }

      const task = (async () => {
        let tasks = buildTasks()
        if (!tasks.length && allowRetryFailure) {
          clearTrailerSourceCache(cacheKey)
          tasks = buildTasks()
        }
        if (!tasks.length) {
          throw new Error(
            zh('在线片源暂时不可用，请稍后重试', 'Online sources are temporarily unavailable')
          )
        }
        const { source } = await selectOnlineSource(tasks, {
          preferTrailer: true,
          graceMs: 2500,
        })
        if (isPlayableOnlineSource(source)) {
          setCachedTrailerSource(cacheKey, source)
        }
        return source
      })()
      trailerInflight.set(cacheKey, task)
      try {
        const source = await task
        return { code, source }
      } finally {
        trailerInflight.delete(cacheKey)
      }
    },
    []
  )

  const onlineSourceToPlayer = useCallback((code, source) => {
    const provider = String(source.provider || '').trim()
    const isTrailer = String(source.kind || '').toLowerCase() === 'trailer'
    const providerLabel = isTrailer
      ? `${provider || zh('在线片源', 'Online stream')}${zh('（预告片）', ' (Trailer)')}`
      : provider
    const streamType =
      source.stream_type === 'iframe'
        ? 'iframe'
        : source.stream_type === 'direct'
          ? 'direct'
          : 'hls'
    return [
      { id: 0, code, filename: providerLabel ? `${code} · ${providerLabel}` : code },
      {
        src: source.stream_url || '',
        streamType,
        iframeUrl: source.iframe_url || '',
        referer: source.referer || '',
        provider: providerLabel,
        pageUrl: source.page_url || '',
        qualities: source.qualities || null,
      },
    ]
  }, [])

  const handleOnlineResolveError = useCallback(
    (err) => {
      const message = getErrorMessage(err)
      const verification = message.match(/https?:\/\/[^\s，。；、）)]+/)
      if (verification && message.includes('验证')) {
        setOnlineVerificationUrl(verification[0])
        return
      }
      const hint = isOnlineStreamBridgeReady()
        ? ''
        : zh(
            '（安装 JavBoss 助手扩展，或在 Tampermonkey 中安装「JavBoss 在线片源助手」脚本后可在页面内播放）',
            ' (Install the JavBoss extension or the JavBoss online stream userscript to play in the page)'
          )
      showCenterToast(`${message}${hint}`)
    },
    [showCenterToast]
  )

  const handleJavOnlinePlay = useCallback(
    async (item) => {
      trailerGenerationRef.current += 1
      try {
        const { code, source } = await resolveOnlineSource(item)
        openOnlinePlayer(...onlineSourceToPlayer(code, source))
      } catch (err) {
        handleOnlineResolveError(err)
      }
    },
    [resolveOnlineSource, onlineSourceToPlayer, openOnlinePlayer, handleOnlineResolveError]
  )

  // Warm the source cache while the detail page is open so the first click
  // starts playback instead of waiting for the provider round trip.
  const prefetchJavTrailer = useCallback(
    (item) => {
      const code = String(item?.code || '').trim()
      const javID = Number(item?.id)
      if (!code || !Number.isFinite(javID) || javID <= 0) return
      const cacheKey = `${code.toLowerCase()}:${javID}`
      if (getCachedTrailerSource(cacheKey)) return
      resolveOnlineSource(item, { preferTrailer: true }).catch(() => {})
    },
    [resolveOnlineSource]
  )

  // Trailer-first, instant-open playback: pop the player immediately in a
  // pending state, then resolve the source in the background and inject it.
  const handleJavTrailerPlay = useCallback(
    (item) => {
      const code = String(item?.code || '').trim()
      if (!code) {
        showCenterToast(zh('该条目缺少番号，无法匹配在线片源', 'This item has no code'))
        return
      }
      const javID = Number(item?.id)
      const cacheKey = Number.isFinite(javID) && javID > 0 ? `${code.toLowerCase()}:${javID}` : ''
      const generation = ++trailerGenerationRef.current
      openOnlinePlayer(
        { id: 0, code, filename: `${code} · ${zh('正在解析片源', 'Resolving source')}` },
        { pending: true, provider: zh('预告片', 'Trailer') }
      )
      const load = async () => {
        try {
          const resolved = await resolveOnlineSource(item, {
            preferTrailer: true,
            allowRetryFailure: true,
          })
          if (generation !== trailerGenerationRef.current) return
          const source = pickPreviewSource([resolved.source])
          if (!source) throw new Error(zh('未找到可用的在线片源', 'No online stream was found'))
          openOnlinePlayer(...onlineSourceToPlayer(resolved.code, source))
        } catch (err) {
          if (generation !== trailerGenerationRef.current) return
          const message = getErrorMessage(err)
          if (message.includes('验证') && message.match(/https?:\/\//)) {
            setOnlineVerificationUrl(message.match(/https?:\/\/[^\s，。；、）)]+/)[0])
          }
          // Keep the error in the player so the user can retry or close.
          setPlayerOnline({
            pending: true,
            provider: zh('预告片', 'Trailer'),
            error: message,
            onRetry: () => {
              if (cacheKey) clearTrailerSourceCache(cacheKey)
              handleJavTrailerPlay(item)
            },
          })
        }
      }
      void load()
    },
    [openOnlinePlayer, resolveOnlineSource, onlineSourceToPlayer, showCenterToast]
  )

  useLayoutEffect(() => {
    trailerPlayRef.current = handleJavTrailerPlay
  }, [handleJavTrailerPlay])

  const closePlayerWithTrailerCancel = useCallback(() => {
    trailerGenerationRef.current += 1
    closePlayer()
  }, [closePlayer])

  const handleJavOpenFile = useCallback(
    (video, item) => {
      if (!ensureOpenFileAvailable()) return
      const videos = item?.videos || (video ? [video] : [])
      if (videos.length > 1) {
        if (alternatePlayer === 'mpv') {
          playVideos(videos, 'mpv').catch((err) => {
            showCenterToast(getErrorMessage(err))
          })
          return
        }
        setJavVideoPickerAction('open')
        setJavVideoPickerItem(item)
        setJavVideoPickerOpen(true)
        return
      }
      const target = video && isVideoOpenable(video) ? video : videos.find(isVideoOpenable)
      if (!target) return
      handleOpenAlternatePlayer(target)
    },
    [
      ensureOpenFileAvailable,
      alternatePlayer,
      playVideos,
      showCenterToast,
      handleOpenAlternatePlayer,
      isVideoOpenable,
    ]
  )

  const handleJavRevealFile = useCallback(
    (video, item) => {
      if (!ensureRevealAvailable()) return
      const videos = item?.videos || (video ? [video] : [])
      if (videos.length > 1) {
        setJavVideoPickerAction('reveal')
        setJavVideoPickerItem(item)
        setJavVideoPickerOpen(true)
        return
      }
      const target = video && isVideoOpenable(video) ? video : videos.find(isVideoOpenable)
      if (!target) return
      handleRevealVideoFile(target)
    },
    [ensureRevealAvailable, handleRevealVideoFile, isVideoOpenable]
  )

  const openVideoScreenshots = useCallback((video) => {
    setScreenshotsAllowSetCover(true)
    setScreenshotsVideo(video)
  }, [])

  const openJavScreenshots = useCallback((video) => {
    setScreenshotsAllowSetCover(false)
    setScreenshotsVideo(video)
  }, [])

  const handleJavOpenScreenshots = useCallback(
    (video, item) => {
      const videos = item?.videos || (video ? [video] : [])
      if (videos.length > 1) {
        setJavVideoPickerAction('screenshots')
        setJavVideoPickerItem(item)
        setJavVideoPickerOpen(true)
        return
      }
      const target = video && isVideoOpenable(video) ? video : videos.find(isVideoOpenable)
      if (!target) return
      openJavScreenshots(target)
    },
    [isVideoOpenable, openJavScreenshots]
  )

  const handleSelectJavVideo = useCallback(
    async (video) => {
      if (!video) return
      if (javVideoPickerAction === 'play') {
        handleOpenPlayer(video)
        closeJavVideoPicker()
        return
      }
      if (javVideoPickerAction === 'open') {
        handleOpenAlternatePlayer(video)
        closeJavVideoPicker()
        return
      }
      if (javVideoPickerAction === 'screenshots') {
        if (isVideoOpenable(video)) {
          openJavScreenshots(video)
          closeJavVideoPicker()
        }
        return
      }
      try {
        if (javVideoPickerAction === 'reveal') {
          handleRevealVideoFile(video)
        }
      } catch (err) {
        console.error(
          javVideoPickerAction === 'open'
            ? zh('打开文件失败', 'Failed to open file')
            : zh('打开所在位置失败', 'Failed to reveal file'),
          err
        )
        showCenterToast(getErrorMessage(err))
      } finally {
        closeJavVideoPicker()
      }
    },
    [
      closeJavVideoPicker,
      handleOpenAlternatePlayer,
      handleOpenPlayer,
      handleRevealVideoFile,
      isVideoOpenable,
      javVideoPickerAction,
      openJavScreenshots,
      showCenterToast,
    ]
  )

  const handleSelectVideoLocation = useCallback(
    async (video) => {
      if (!video) return
      if (locationPickerAction === 'play') {
        playVideoWith(video, defaultPlayer)
        closeLocationPicker()
        return
      }
      if (locationPickerAction === 'open') {
        playVideoWith(video, alternatePlayer)
        closeLocationPicker()
        return
      }
      try {
        if (locationPickerAction === 'reveal') {
          await revealVideoFile(video)
        }
      } catch (err) {
        console.error(zh('打开所在位置失败', 'Failed to reveal file'), err)
        showCenterToast(getErrorMessage(err))
      } finally {
        closeLocationPicker()
      }
    },
    [
      alternatePlayer,
      closeLocationPicker,
      defaultPlayer,
      locationPickerAction,
      playVideoWith,
      revealVideoFile,
      showCenterToast,
    ]
  )

  const handleVideoCoverChanged = useCallback(
    (updated) => {
      const targetID = Number(updated?.id || screenshotsVideo?.id || 0)
      if (!targetID) return
      const coverScreenshotName =
        typeof updated?.cover_screenshot_name === 'string' ? updated.cover_screenshot_name : ''
      const updatedAt = updated?.updated_at || new Date().toISOString()

      if (screenshotsVideo?.id === targetID) {
        setScreenshotsVideo((current) =>
          current?.id === targetID
            ? {
                ...current,
                ...(updated || {}),
                cover_screenshot_name: coverScreenshotName,
                updated_at: updatedAt,
              }
            : current
        )
      }
      useStore.setState((state) => ({
        videos: Array.isArray(state.videos)
          ? state.videos.map((video) =>
              video?.id === targetID
                ? {
                    ...video,
                    ...(updated || {}),
                    cover_screenshot_name: coverScreenshotName,
                    updated_at: updatedAt,
                  }
                : video
            )
          : state.videos,
        javItems: Array.isArray(state.javItems)
          ? state.javItems.map((item) => {
              if (!Array.isArray(item?.videos)) return item
              let changed = false
              const nextVideos = item.videos.map((video) => {
                if (video?.id !== targetID) return video
                changed = true
                return {
                  ...video,
                  ...(updated || {}),
                  cover_screenshot_name: coverScreenshotName,
                  updated_at: updatedAt,
                }
              })
              return changed ? { ...item, videos: nextVideos } : item
            })
          : state.javItems,
      }))
    },
    [screenshotsVideo?.id]
  )

  const javVideoPickerTitle =
    javVideoPickerAction === 'open'
      ? alternatePlayer === 'mpv'
        ? zh('选择使用MPV播放器播放的文件', 'Choose a file to play with MPV player')
        : alternatePlayer === 'system'
          ? zh('选择使用系统播放器播放的文件', 'Choose a file to play with system player')
          : zh('选择使用网页播放器播放的文件', 'Choose a file to play in the web player')
      : javVideoPickerAction === 'screenshots'
        ? zh('选择查看截图的文件', 'Choose a file to view screenshots')
        : javVideoPickerAction === 'reveal'
          ? zh('选择定位文件', 'Choose a file to reveal')
          : defaultPlayer === 'system'
            ? zh('选择使用系统播放器播放的文件', 'Choose a file to play with system player')
            : defaultPlayer === 'browser'
              ? zh('选择使用网页播放器播放的文件', 'Choose a file to play in the web player')
              : zh('选择使用MPV播放器播放的文件', 'Choose a file to play with MPV player')

  const javVideoPickerEmptyText =
    javVideoPickerAction === 'play'
      ? zh('暂无可播放文件', 'No playable files')
      : javVideoPickerAction === 'screenshots'
        ? zh('暂无可查看截图的文件', 'No files with screenshots available')
        : zh('暂无可用文件', 'No available files')
  return {
    javVideoPickerOpen,
    javVideoPickerItem,
    javVideoPickerAction,
    onlineVerificationUrl,
    closeOnlineVerification,
    locationPickerOpen,
    locationPickerChoices,
    locationPickerAction,
    playerVideo,
    playerOnline,
    playerPlaylist,
    playerIndex,
    selectPlayerVideo,
    closePlayer,
    playerStartTime,
    screenshotsVideo,
    setScreenshotsVideo,
    screenshotsAllowSetCover,
    javVideoChoices,
    locationPickerItem,
    browserPlaybackOnly,
    containerMode,
    desktopIntegrationEnabled,
    bulkPlaybackEnabled,
    defaultPlayer,
    alternatePlayer,
    alternatePlayerLabel,
    ensurePlaylistAvailable,
    isVideoOpenable,
    closeLocationPicker,
    playVideoFromTime,
    handleOpenPlayer,
    handleOpenAlternatePlayer,
    handleRevealVideoFile,
    closeJavVideoPicker,
    playVideos,
    handleJavPlay,
    handleJavOnlinePlay,
    handleJavTrailerPlay,
    prefetchJavTrailer,
    closePlayerWithTrailerCancel,
    handleJavOpenFile,
    handleJavRevealFile,
    openVideoScreenshots,
    openJavScreenshots,
    handleJavOpenScreenshots,
    handleSelectJavVideo,
    handleSelectVideoLocation,
    handleVideoCoverChanged,
    javVideoPickerTitle,
    javVideoPickerEmptyText,
  }
}
