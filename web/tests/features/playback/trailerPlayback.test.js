import assert from 'node:assert/strict'
import test from 'node:test'

import {
  pickPreviewSource,
  isLocalFileMissingError,
} from '../../../src/features/playback/trailerPlayback.js'

test('pickPreviewSource prefers a trailer over a full stream', () => {
  const source = pickPreviewSource([
    { kind: 'stream', stream_type: 'hls', stream_url: 'https://x/full.m3u8' },
    {
      kind: 'trailer',
      stream_type: 'hls',
      stream_url: 'https://x/trailer.m3u8',
      provider: 'javxy',
    },
  ])
  assert.equal(source.stream_url, 'https://x/trailer.m3u8')
  assert.equal(source.kind, 'trailer')
})

test('pickPreviewSource falls back to the first playable source', () => {
  const source = pickPreviewSource([
    { kind: 'stream', iframe_url: 'https://x/embed' },
    { kind: 'stream', stream_url: 'https://x/full.m3u8' },
  ])
  assert.equal(source.iframe_url, 'https://x/embed')
})

test('pickPreviewSource ignores empty sources', () => {
  assert.equal(pickPreviewSource([]), null)
  assert.equal(pickPreviewSource([{ kind: 'trailer' }, null]), null)
})

test('isLocalFileMissingError recognizes missing-file errors', () => {
  assert.equal(isLocalFileMissingError(new Error('视频文件不存在或已被移动')), true)
  assert.equal(isLocalFileMissingError(new Error('video file does not exist')), true)
  assert.equal(isLocalFileMissingError(new Error('ENOENT: no such file')), true)
})

test('isLocalFileMissingError rejects unrelated errors', () => {
  assert.equal(isLocalFileMissingError(new Error('mpv not found')), false)
  assert.equal(isLocalFileMissingError(new Error('播放文件失败')), false)
  assert.equal(isLocalFileMissingError(null), false)
})
