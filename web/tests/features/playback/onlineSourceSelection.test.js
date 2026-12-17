import test from 'node:test'
import assert from 'node:assert/strict'
import {
  isPlayableOnlineSource,
  isTrailerOnlineSource,
  selectOnlineSource,
} from '../../../src/features/playback/onlineSourceSelection.js'

test('returns the first trailer immediately', async () => {
  const result = await selectOnlineSource([
    { key: 'backend', promise: Promise.resolve({ kind: 'trailer', stream_url: 't' }) },
    { key: 'bridge', promise: new Promise(() => {}) },
  ])
  assert.equal(result.key, 'backend')
})

test('prefers a slower trailer within the grace window', async () => {
  const result = await selectOnlineSource(
    [
      { key: 'bridge', promise: Promise.resolve({ kind: 'stream', stream_url: 's' }) },
      {
        key: 'backend',
        promise: new Promise((resolve) =>
          setTimeout(() => resolve({ kind: 'trailer', stream_url: 't' }), 30)
        ),
      },
    ],
    { preferTrailer: true, graceMs: 200 }
  )
  assert.equal(result.key, 'backend')
})

test('falls back to a playable stream when the trailer misses the window', async () => {
  const result = await selectOnlineSource(
    [
      { key: 'bridge', promise: Promise.resolve({ kind: 'stream', stream_url: 's' }) },
      { key: 'backend', promise: new Promise(() => {}) },
    ],
    { preferTrailer: true, graceMs: 20 }
  )
  assert.equal(result.key, 'bridge')
})

test('rejects when every source fails', async () => {
  await assert.rejects(
    selectOnlineSource([
      { key: 'bridge', promise: Promise.reject(new Error('boom')) },
      { key: 'backend', promise: Promise.reject(new Error('down')) },
    ])
  )
})

test('recognizes playable and trailer sources', () => {
  assert.equal(isPlayableOnlineSource({ stream_url: 'x' }), true)
  assert.equal(isPlayableOnlineSource({ iframe_url: 'x' }), true)
  assert.equal(isPlayableOnlineSource({}), false)
  assert.equal(isTrailerOnlineSource({ kind: 'Trailer' }), true)
  assert.equal(isTrailerOnlineSource({ kind: 'stream' }), false)
})

test('returns a single source without waiting for the grace window', async () => {
  const started = Date.now()
  const result = await selectOnlineSource(
    [{ key: 'backend', promise: Promise.resolve({ kind: 'stream', stream_url: 's' }) }],
    { preferTrailer: true, graceMs: 500 }
  )
  assert.equal(result.key, 'backend')
  assert.ok(Date.now() - started < 300)
})
