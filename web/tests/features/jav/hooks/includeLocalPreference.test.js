import assert from 'node:assert/strict'
import { afterEach, beforeEach, test } from 'node:test'

// The two scopes must stay independent: widening recommendations to show works
// that are already local must not widen the library list, and vice versa.
function createStorage() {
  const values = new Map()
  return {
    getItem: (key) => (values.has(key) ? values.get(key) : null),
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
    clear: () => values.clear(),
  }
}

let originalWindow

beforeEach(() => {
  originalWindow = globalThis.window
  globalThis.window = {
    localStorage: createStorage(),
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() {},
  }
})

afterEach(() => {
  globalThis.window = originalWindow
})

test('each scope falls back to its own default', async () => {
  const { readIncludeLocal } = await import(
    '../../../../src/features/jav/hooks/includeLocalPreference.js'
  )
  assert.equal(readIncludeLocal('list'), true, '列表默认含本地')
  assert.equal(readIncludeLocal('similar'), false, '推荐默认不含本地')
})

test('writing one scope leaves the other untouched', async () => {
  const { readIncludeLocal, writeIncludeLocal } = await import(
    '../../../../src/features/jav/hooks/includeLocalPreference.js'
  )
  writeIncludeLocal('list', false)
  assert.equal(readIncludeLocal('list'), false)
  assert.equal(readIncludeLocal('similar'), false, '推荐仍是默认值，不受列表影响')

  writeIncludeLocal('similar', true)
  assert.equal(readIncludeLocal('similar'), true)
  assert.equal(readIncludeLocal('list'), false, '列表仍是自己写入的值')
})

test('unknown scope degrades to the list default', async () => {
  const { readIncludeLocal } = await import(
    '../../../../src/features/jav/hooks/includeLocalPreference.js'
  )
  assert.equal(readIncludeLocal('nope'), true)
})
