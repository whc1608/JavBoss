import assert from 'node:assert/strict'
import test from 'node:test'
import { getCoverImageStyle, getTagClass } from '../../../src/features/jav/javCardPresentation.js'

test('tag classes distinguish user tags and high-saturation mode', () => {
  const user = { id: 2, name: 'Custom', provider: 3 }
  const scraped = { id: 1, name: 'Scraped', provider: 1 }

  assert.equal(getTagClass(user, true), 'bg-emerald-500 text-white hover:bg-emerald-600')
  assert.equal(getTagClass(scraped, true), 'bg-orange-500 text-white hover:bg-orange-600')
  assert.equal(
    getTagClass(user, false),
    'bg-emerald-200 text-emerald-700 hover:bg-emerald-300 dark:bg-emerald-500 dark:text-white dark:hover:bg-emerald-600'
  )
  assert.equal(
    getTagClass(scraped, false),
    'bg-orange-200 text-orange-700 hover:bg-orange-300 dark:bg-orange-500 dark:text-white dark:hover:bg-orange-600'
  )
})

test('cover image style crops the right side in portrait and contains in landscape', () => {
  assert.deepEqual(getCoverImageStyle(true), {
    className: 'object-cover object-right',
    style: { objectPosition: '100% center' },
  })
  assert.deepEqual(getCoverImageStyle(true, 0.25), {
    className: 'object-cover object-right',
    style: { objectPosition: '25% center' },
  })
  assert.deepEqual(getCoverImageStyle(false, 0.25), {
    className: 'object-contain object-top',
    style: undefined,
  })
  assert.deepEqual(getCoverImageStyle(true, null), {
    className: 'object-cover object-right',
    style: { objectPosition: '100% center' },
  })
})
