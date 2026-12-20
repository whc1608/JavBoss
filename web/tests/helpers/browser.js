import assert from 'node:assert/strict'
import { existsSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { after } from 'node:test'
import { createServer } from 'vite'
import { chromePath, startChrome } from './chrome.js'

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const settleMs = Number(process.env.JAVBOSS_WAIT_SETTLE_MS ?? 0)

export const browserUnavailable = !existsSync(chromePath) || typeof WebSocket === 'undefined'

const root = fileURLToPath(new URL('../../', import.meta.url))
const chromeSessions = new Map()
const viteServers = new Map()
let contextCount = 0
let sequence = 0

const argsKey = (args) => JSON.stringify([...args].sort())
const serverKey = (cacheDir, plugins) =>
  JSON.stringify([cacheDir, plugins.map((plugin) => plugin.name)])

async function getViteServer(cacheDir, plugins) {
  const key = serverKey(cacheDir, plugins)
  let entry = viteServers.get(key)
  if (entry) return entry
  const server = await createServer({
    root,
    cacheDir,
    plugins: [
      ...plugins,
      {
        name: 'browser-fixture-images',
        configureServer(server) {
          const prefixes = Object.keys(server.config.server.proxy || {})
          server.middlewares.use((request, response, next) => {
            // <img> bypasses the fixtures' window.fetch mocks. Explicit fixture
            // middleware runs first; otherwise model a missing backend image.
            const path = new URL(request.url, 'http://localhost').pathname
            if (
              request.headers['sec-fetch-dest'] !== 'image' ||
              !prefixes.some((prefix) => path === prefix || path.startsWith(`${prefix}/`))
            )
              return next()
            response.writeHead(404, { 'Cache-Control': 'no-store' })
            response.end()
          })
        },
      },
    ],
    server: { port: 0, host: '127.0.0.1' },
  })
  await server.listen()
  entry = { server, origin: `http://127.0.0.1:${server.httpServer.address().port}` }
  viteServers.set(key, entry)
  return entry
}

async function createBrowserDispatcher(port) {
  const { webSocketDebuggerUrl } = await (
    await fetch(`http://127.0.0.1:${port}/json/version`)
  ).json()
  const socket = new WebSocket(webSocketDebuggerUrl)
  await new Promise((resolve) => socket.addEventListener('open', resolve, { once: true }))
  const pending = new Map()
  socket.addEventListener('message', ({ data }) => {
    const message = JSON.parse(data)
    if (pending.has(message.id)) {
      pending.get(message.id)(message)
      pending.delete(message.id)
    }
  })
  const command = (method, params = {}, sessionId) =>
    new Promise((resolve) => {
      const id = ++sequence
      pending.set(id, resolve)
      socket.send(JSON.stringify({ id, method, params, ...(sessionId ? { sessionId } : {}) }))
    })
  return { socket, command }
}

async function getChromeSession(chromeArgs) {
  const key = argsKey(chromeArgs)
  let session = chromeSessions.get(key)
  if (session) return session
  // The shared process outlives any single test, so it must not inherit the
  // first caller's t.after hook; the module-level teardown closes it instead.
  const lifecycle = { after() {} }
  const { port, close } = await startChrome(lifecycle, { args: chromeArgs })
  const dispatcher = await createBrowserDispatcher(port)
  session = { port, close, ...dispatcher }
  chromeSessions.set(key, session)
  return session
}

after(async () => {
  for (const { server } of viteServers.values()) await server.close()
  viteServers.clear()
  for (const session of chromeSessions.values()) {
    session.socket.close()
    await session.close()
  }
  chromeSessions.clear()
})

// CI runs one fixture server per shard and passes it to every test file through
// the environment, so a shard pays the Vite startup cost once. Locally the
// module-level cache below already memoises servers; both paths share the same
// openBrowser contract.
let sharedServer

export async function globalSetup() {
  const entry = await getViteServer('node_modules/.vite-browser-shard', [])
  sharedServer = entry
  process.env.JAVBOSS_TEST_ORIGIN = entry.origin
}

export async function globalTeardown() {
  if (!sharedServer) return
  await sharedServer.server.close()
  viteServers.delete(serverKey('node_modules/.vite-browser-shard', []))
  sharedServer = null
  delete process.env.JAVBOSS_TEST_ORIGIN
}

export function browserPoolStats() {
  return {
    chromeProcesses: chromeSessions.size,
    viteServers: viteServers.size,
    contexts: contextCount,
  }
}

export async function openBrowser(
  t,
  { cacheDir = 'node_modules/.vite-app-test', plugins = [], chromeArgs = [] } = {}
) {
  // A shard-wide server only fits tests that need no custom transforms or
  // middleware; those still spin up their own instance below.
  const sharedOrigin = plugins.length === 0 ? process.env.JAVBOSS_TEST_ORIGIN : ''
  const origin = sharedOrigin || (await getViteServer(cacheDir, plugins)).origin
  const { command: browserCommand } = await getChromeSession(chromeArgs)

  const { result: browserVersion } = await browserCommand('Browser.getVersion')
  const {
    result: { browserContextId },
  } = await browserCommand('Target.createBrowserContext')
  contextCount += 1
  t.after(() => browserCommand('Target.disposeBrowserContext', { browserContextId }))

  const {
    result: { targetId },
  } = await browserCommand('Target.createTarget', {
    url: 'about:blank',
    browserContextId,
  })
  const {
    result: { sessionId },
  } = await browserCommand('Target.attachToTarget', {
    targetId,
    flatten: true,
  })

  const command = (method, params = {}) => browserCommand(method, params, sessionId)
  // Fixtures assert English UI text. Pin the browser language instead of
  // inheriting the developer's OS language (Chrome on macOS ignores --lang).
  await command('Emulation.setUserAgentOverride', {
    userAgent: browserVersion.userAgent,
    acceptLanguage: 'en-US,en',
  })

  const evaluate = async (expression) => {
    const reply = await command('Runtime.evaluate', {
      expression,
      returnByValue: true,
      awaitPromise: true,
    })
    assert.ok(!reply.error && !reply.result?.exceptionDetails, JSON.stringify(reply))
    return reply.result.result.value
  }
  const waitFor = async (expression) => {
    for (let i = 0; i < 100; i++) {
      if (await evaluate(`Boolean(${expression})`)) {
        await pause(settleMs)
        return
      }
      await pause(50)
    }
    assert.fail(`Timed out: ${expression}; URL: ${await evaluate('location.href')}`)
  }
  const reloadPage = async () => {
    const previousTimeOrigin = await evaluate('performance.timeOrigin')
    await command('Page.reload')
    // The CDP reply can arrive while the previous document is still visible.
    await waitFor(`performance.timeOrigin !== ${previousTimeOrigin}`)
  }
  return { origin, command, evaluate, waitFor, reloadPage }
}
