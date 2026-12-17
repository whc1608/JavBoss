import assert from 'node:assert/strict'
import test from 'node:test'
import { getWatchIconFills } from '../../../src/features/playback/watchTime.js'

test('watch icon fills render half-hour increments across three icons', () => {
  const clip = (percent) => `inset(0 ${percent}% 0 0)`
  for (const [watchedMs, expected] of [
    [900000, [50, 100, 100]],
    [1800000, [0, 100, 100]],
    [2700000, [0, 50, 100]],
    [3600000, [0, 0, 100]],
    [4500000, [0, 0, 50]],
    [5400000, [0, 0, 0]],
    [12600000, [0, 0, 0]],
  ]) {
    assert.deepEqual(
      getWatchIconFills(watchedMs, 30).map((fill) => fill.clipPath),
      expected.map(clip)
    )
  }
})

test('watch icon fills use the configured minutes per icon', () => {
  const clip = (percent) => `inset(0 ${percent}% 0 0)`
  const clips = (fills) => fills.map((fill) => fill.clipPath)
  assert.deepEqual(clips(getWatchIconFills(2700000, 60)), [clip(25), clip(100), clip(100)])
  assert.deepEqual(clips(getWatchIconFills(0, 30)), [clip(100), clip(100), clip(100)])
  assert.deepEqual(clips(getWatchIconFills(-1000, 30)), [clip(100), clip(100), clip(100)])
})
