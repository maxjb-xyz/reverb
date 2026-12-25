// Reverb's service worker. It keeps the app itself, the lists you last looked at
// and the music you saved on this device, so Reverb opens and plays without a
// connection. Normal streaming never passes through here.
//
// __VERSION__ and __ASSETS__ are filled in by the build (vite.config.ts).

const VERSION = '__VERSION__'
const ASSETS = __ASSETS__
const SHELL_PREFIX = 'reverb-shell-'
const SHELL = SHELL_PREFIX + VERSION
const API = 'reverb-api'
const AUDIO = 'reverb-audio'
const COVERS = 'reverb-covers'
const API_WAIT_MS = 6000

// Answers worth keeping for offline: who you are and what your lists hold.
const API_KEEP =
  /^\/api\/v1\/(setup\/status|me|likes|playlists(\/(?!external)[^/]+)?|mixes(\/[^/]+)?|album\/library\/[^/]+|library\/(status|artists|albums|tracks|artist\/[^/]+|album\/[^/]+))$/

self.addEventListener('install', (event) => {
  event.waitUntil(
    (async () => {
      const cache = await caches.open(SHELL)
      // 'reload' skips the HTTP cache, so index.html always matches its assets.
      await cache.addAll(['/', ...ASSETS].map((u) => new Request(u, { cache: 'reload' })))
      await self.skipWaiting()
    })(),
  )
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      // Keep one older version: tabs opened before an update still load their
      // pages from it.
      const shells = (await caches.keys()).filter((k) => k.startsWith(SHELL_PREFIX) && k !== SHELL)
      await Promise.all(shells.slice(0, -1).map((k) => caches.delete(k)))
      await self.clients.claim()
    })(),
  )
})

self.addEventListener('fetch', (event) => {
  const { request } = event
  const url = new URL(request.url)
  if (url.origin !== self.location.origin) return
  const path = url.pathname

  if (request.method !== 'GET') {
    // Signing in or out: the next person must not see these lists.
    if (path.startsWith('/api/v1/auth/')) event.waitUntil(caches.delete(API))
    return
  }
  if (path.startsWith('/offline/audio/')) event.respondWith(savedAudio(request, path))
  else if (path.startsWith('/api/v1/cover/')) event.respondWith(cover(request, path))
  else if (API_KEEP.test(path)) event.respondWith(api(event))
  else if (path.startsWith('/api/')) return
  else if (request.mode === 'navigate') event.respondWith(page(request))
  else if (ASSETS.includes(path) || path.startsWith('/assets/')) event.respondWith(asset(request))
})

async function asset(request) {
  return (await caches.match(request)) || fetch(request)
}

async function page(request) {
  try {
    const res = await fetch(request)
    if (res.status < 500) return res
  } catch {
    /* offline */
  }
  const cache = await caches.open(SHELL)
  return (await cache.match('/')) || Response.error()
}

async function cover(request, path) {
  try {
    const res = await fetch(request)
    if (res.ok || res.status < 500) return res
  } catch {
    /* offline */
  }
  const cache = await caches.open(COVERS)
  // One size is saved; any request for that picture gets it.
  return (await cache.match(path, { ignoreSearch: true })) || Response.error()
}

// Always ask the server first; fall back to the last answer when it can't be
// reached or takes too long. The page is told which one it got.
async function api(event) {
  const { request } = event
  const cache = await caches.open(API)
  const network = fetch(request).then((res) => {
    if (res.ok) event.waitUntil(cache.put(request, res.clone()))
    return res
  })
  network.catch(() => {})
  let timer
  const slow = new Promise((resolve) => {
    timer = setTimeout(() => resolve(null), API_WAIT_MS)
  })
  let res = null
  try {
    res = await Promise.race([network, slow])
  } catch {
    /* offline */
  }
  clearTimeout(timer)
  if (res && ![502, 504].includes(res.status)) {
    tell(event, true)
    return res
  }
  const kept = await cache.match(request)
  if (kept) {
    tell(event, false)
    return kept
  }
  return res || network
}

function tell(event, reachable) {
  event.waitUntil(
    self.clients.get(event.clientId).then((c) => c && c.postMessage({ type: 'server-reachable', reachable })),
  )
}

async function savedAudio(request, path) {
  const cache = await caches.open(AUDIO)
  const res = await cache.match(path)
  const range = request.headers.get('Range')
  if (!res) {
    // The browser cleared it: stream instead.
    return fetch('/api/v1/stream/' + path.slice('/offline/audio/'.length), {
      credentials: 'include',
      headers: range ? { Range: range } : {},
    })
  }
  const blob = await res.blob()
  const type = res.headers.get('Content-Type') || 'audio/mpeg'
  const m = /^bytes=(\d*)-(\d*)$/.exec(range || '')
  if (!m || (!m[1] && !m[2])) {
    return new Response(blob, {
      headers: { 'Content-Type': type, 'Content-Length': String(blob.size), 'Accept-Ranges': 'bytes' },
    })
  }
  const start = m[1] ? Number(m[1]) : Math.max(0, blob.size - Number(m[2]))
  const end = m[1] && m[2] ? Math.min(Number(m[2]), blob.size - 1) : blob.size - 1
  if (start > end) {
    return new Response(null, { status: 416, headers: { 'Content-Range': `bytes */${blob.size}` } })
  }
  return new Response(blob.slice(start, end + 1, type), {
    status: 206,
    headers: {
      'Content-Type': type,
      'Content-Length': String(end - start + 1),
      'Content-Range': `bytes ${start}-${end}/${blob.size}`,
      'Accept-Ranges': 'bytes',
    },
  })
}
