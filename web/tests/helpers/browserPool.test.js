import assert from 'node:assert/strict'
import test from 'node:test'
import { browserPoolStats, browserUnavailable, openBrowser } from './browser.js'

const fixtureUrl = (browser) => `${browser.origin}/tests/fixtures/app.html`

test(
  'openBrowser reuses the Chrome process and Vite server across calls in one file',
  { skip: browserUnavailable, timeout: 60000 },
  async (t) => {
    const before = browserPoolStats()
    const first = await openBrowser(t, { cacheDir: 'node_modules/.vite-browser-pool-test' })
    const afterFirst = browserPoolStats()
    const second = await openBrowser(t, { cacheDir: 'node_modules/.vite-browser-pool-test' })
    const afterSecond = browserPoolStats()

    assert.ok(afterFirst.chromeProcesses > before.chromeProcesses)
    assert.equal(afterSecond.chromeProcesses, afterFirst.chromeProcesses)
    assert.equal(afterSecond.viteServers, afterFirst.viteServers)
    assert.equal(afterSecond.contexts, afterFirst.contexts + 1)
    assert.equal(second.origin, first.origin)
  }
)

test(
  'openBrowser isolates localStorage between browser contexts',
  { skip: browserUnavailable, timeout: 60000 },
  async (t) => {
    const cacheDir = 'node_modules/.vite-browser-pool-isolation-test'
    const first = await openBrowser(t, { cacheDir })
    await first.command('Page.navigate', { url: fixtureUrl(first) })
    await first.waitFor('document.querySelector("#root")')
    await first.evaluate(`localStorage.setItem('browser-pool-probe', 'first')`)

    const second = await openBrowser(t, { cacheDir })
    await second.command('Page.navigate', { url: fixtureUrl(second) })
    await second.waitFor('document.querySelector("#root")')
    assert.equal(await second.evaluate(`localStorage.getItem('browser-pool-probe')`), null)
  }
)

test(
  'waitFor returns promptly when the condition is already true',
  { skip: browserUnavailable, timeout: 60000 },
  async (t) => {
    const browser = await openBrowser(t, { cacheDir: 'node_modules/.vite-browser-pool-wait-test' })
    await browser.command('Page.navigate', { url: fixtureUrl(browser) })
    await browser.waitFor('document.querySelector("#root")')
    await browser.waitFor('true') // warm up the CDP round trip

    const started = Date.now()
    for (let i = 0; i < 10; i++) await browser.waitFor('true')
    const elapsed = (Date.now() - started) / 10
    assert.ok(elapsed < 50, `waitFor averaged ${elapsed}ms with the condition already true`)
  }
)
