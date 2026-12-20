export function javBulkQuery(state, sort) {
  return {
    search: state.navigation?.pages['jav-list'].search ?? state.javSearchTerm ?? '',
    idolIds: state.javIdolIds || [],
    tagIds: state.javTags || [],
    studioId: state.javStudioId,
    seriesId: state.javSeriesId,
    prefix: state.javPrefix,
    soloOnly: state.javSoloOnly,
    actorCounts: state.javActorCounts,
    movieType: state.javMovieType,
    favoriteRatingEnabled: state.javFavoriteRatingEnabled,
    favoriteRatingMin: state.javFavoriteRatingMin,
    favoriteRatingMax: state.javFavoriteRatingMax,
    favoriteGroupId: state.javFavoriteGroupId,
    // 顶栏「含本地」开关同时决定收藏夹里能否看到只有元数据的作品。
    includeLocal: state.javIncludeLocal !== false,
    sort,
  }
}

export function collectJavVideos(items) {
  const videos = new Map()
  let skipped = 0
  for (const item of items || []) {
    const available = (item?.videos || []).filter((video) => Number(video?.id) > 0)
    if (available.length === 0) skipped += 1
    for (const video of available) {
      const key = video.location_id ? `loc:${video.location_id}` : `vid:${video.id}`
      if (!videos.has(key)) videos.set(key, video)
    }
  }
  return { videos: Array.from(videos.values()), skipped }
}
