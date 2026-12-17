// A recommendation-created record opens with only a code/title and a
// thumbnail. The detail route polls until the background scrape lands these
// scrape-only fields, then stops.
export function needsDetailRefresh(item) {
  const id = Number(item?.id)
  if (!Number.isFinite(id) || id <= 0) return false
  return !item.release_unix && !item.duration_min && !item.studio && !item.series
}
