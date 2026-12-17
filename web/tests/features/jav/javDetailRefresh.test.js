import assert from 'node:assert/strict'
import test from 'node:test'

import { needsDetailRefresh } from '../../../src/features/jav/javDetailRefresh.js'

test('incomplete recommendation-created detail needs a refresh', () => {
  assert.equal(
    needsDetailRefresh({ id: 1, code: 'MUDR-032', title: 'MUDR-032', zh_title: '中文标题' }),
    true
  )
})

test('complete detail does not need a refresh', () => {
  assert.equal(
    needsDetailRefresh({
      id: 1,
      code: 'MUDR-032',
      title: 'Scraped title',
      release_unix: 1700000000,
      duration_min: 145,
    }),
    false
  )
})

test('items without an id are not refreshed', () => {
  assert.equal(needsDetailRefresh({ code: 'MUDR-032' }), false)
  assert.equal(needsDetailRefresh(null), false)
})
