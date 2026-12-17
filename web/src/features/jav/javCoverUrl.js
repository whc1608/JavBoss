// The cover endpoint is stable per code. A version query is required to make
// the browser re-fetch after a background scrape replaces the cover file.
export function buildJavCoverUrl(code, version) {
  if (!code) return null
  const base = `/jav/${encodeURIComponent(code)}/cover`
  return version ? `${base}?v=${version}` : base
}
