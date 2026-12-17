import test from 'node:test'
import assert from 'node:assert/strict'
import {
  clearTrailerSourceCache,
  getCachedTrailerSource,
  isTrailerSourceFailed,
  markTrailerSourceFailed,
  setCachedTrailerSource,
} from '../../../src/features/playback/trailerSourceCache.js'

class MemoryStorage {
  constructor() {
    this.map = new Map()
  }

  getItem(key) {
    return this.map.has(key) ? this.map.get(key) : null
  }

  setItem(key, value) {
    this.map.set(key, String(value))
  }

  removeItem(key) {
    this.map.delete(key)
  }
}

function resetStorage() {
  globalThis.sessionStorage = new MemoryStorage()
}

test('caches and returns a trailer source', () => {
  resetStorage()
  setCachedTrailerSource('abp-123:1', { kind: 'trailer', stream_url: 'https://x/t.m3u8' })
  assert.equal(getCachedTrailerSource('abp-123:1')?.stream_url, 'https://x/t.m3u8')
})

test('expires cached sources with a zero ttl', () => {
  resetStorage()
  setCachedTrailerSource('abp-123:1', { kind: 'trailer', stream_url: 'x' }, 0)
  assert.equal(getCachedTrailerSource('abp-123:1'), null)
})

test('falls back to memory when sessionStorage is unavailable', () => {
  delete globalThis.sessionStorage
  setCachedTrailerSource('abp-123:2', { kind: 'trailer', stream_url: 'memory' })
  assert.equal(getCachedTrailerSource('abp-123:2')?.stream_url, 'memory')
  clearTrailerSourceCache('abp-123:2')
  assert.equal(getCachedTrailerSource('abp-123:2'), null)
})

test('ignores corrupted cached json', () => {
  resetStorage()
  globalThis.sessionStorage.setItem('javboss_trailer_source_v1_bad:1', '{')
  assert.equal(getCachedTrailerSource('bad:1'), null)
})

test('remembers each failed source independently', () => {
  resetStorage()
  markTrailerSourceFailed('abp-123:1', 'extension', 0)
  assert.equal(isTrailerSourceFailed('abp-123:1', 'extension'), false)
  markTrailerSourceFailed('abp-123:1', 'extension')
  markTrailerSourceFailed('abp-123:1', 'backend')
  assert.equal(isTrailerSourceFailed('abp-123:1', 'extension'), true)
  assert.equal(isTrailerSourceFailed('abp-123:1', 'backend'), true)
  assert.equal(isTrailerSourceFailed('abp-123:1', 'userscript'), false)
  clearTrailerSourceCache('abp-123:1')
  assert.equal(isTrailerSourceFailed('abp-123:1', 'extension'), false)
})
