import assert from 'node:assert/strict'
import test from 'node:test'

import { buildJavCoverUrl } from '../../../src/features/jav/javCoverUrl.js'

test('cover url without version stays stable', () => {
  assert.equal(buildJavCoverUrl('DLDSS-440', 0), '/jav/DLDSS-440/cover')
  assert.equal(buildJavCoverUrl('ABC/123', null), '/jav/ABC%2F123/cover')
})

test('cover url with version forces a fresh fetch', () => {
  assert.equal(buildJavCoverUrl('DLDSS-440', 1700000000000), '/jav/DLDSS-440/cover?v=1700000000000')
})

test('missing code returns null', () => {
  assert.equal(buildJavCoverUrl('', 1), null)
  assert.equal(buildJavCoverUrl(null, 1), null)
})
