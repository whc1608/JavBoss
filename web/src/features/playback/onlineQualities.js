const QUALITY_ORDER = [
  '4k',
  'hhb',
  '1080p',
  'hmb',
  '720p',
  'mhb',
  '540p',
  'mmb',
  '480p',
  '396p',
  '360p',
  '240p',
]

// Keep only usable quality->URL pairs, sorted best-first. Unknown labels keep
// their insertion order after the known ones.
export function normalizeOnlineQualities(qualities) {
  if (!qualities || typeof qualities !== 'object') return []
  const entries = Object.entries(qualities).filter(
    ([, url]) => typeof url === 'string' && /^https?:\/\//i.test(url.trim())
  )
  const rank = (key) => {
    const idx = QUALITY_ORDER.indexOf(String(key).toLowerCase())
    return idx < 0 ? QUALITY_ORDER.length : idx
  }
  return entries
    .sort(([a], [b]) => rank(a) - rank(b))
    .map(([quality, url]) => ({ quality, url: url.trim() }))
}

// Pick the URL for a chosen quality, falling back to the first available.
export function qualitySourceUrl(options, selected) {
  if (!options.length) return null
  const match = options.find((item) => item.quality === selected)
  return (match || options[0]).url
}
