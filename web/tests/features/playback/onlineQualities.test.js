import assert from 'node:assert/strict'
import test from 'node:test'

import {
  normalizeOnlineQualities,
  qualitySourceUrl,
} from '../../../src/features/playback/onlineQualities.js'

test('normalizeOnlineQualities sorts best-first and drops invalid URLs', () => {
  const options = normalizeOnlineQualities({
    '720p': 'https://x/720.m3u8',
    '4k': 'https://x/4k.m3u8',
    '1080p': 'javascript:void(0)',
    '360p': 'https://x/360.m3u8',
  })
  assert.deepEqual(
    options.map((o) => o.quality),
    ['4k', '720p', '360p']
  )
})

test('normalizeOnlineQualities handles missing/empty input', () => {
  assert.deepEqual(normalizeOnlineQualities(null), [])
  assert.deepEqual(normalizeOnlineQualities({}), [])
})

test('qualitySourceUrl picks selected or falls back to first', () => {
  const options = [
    { quality: '4k', url: 'https://x/4k.m3u8' },
    { quality: '720p', url: 'https://x/720.m3u8' },
  ]
  assert.equal(qualitySourceUrl(options, '720p'), 'https://x/720.m3u8')
  assert.equal(qualitySourceUrl(options, 'missing'), 'https://x/4k.m3u8')
  assert.equal(qualitySourceUrl([], '4k'), null)
})
