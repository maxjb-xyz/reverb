import { test, expect, type Page, type Route } from '@playwright/test'
import { installApiMocks, installFrameWsMock, installLibraryMocks, librarySong, ownerMe } from './mocks'

const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
const bob = { id: 'user-bob', username: 'bob' }

type Role = 'owner' | 'viewer' | 'collaborator'

function song(i: number, addedBy = 'owner') {
  const s = librarySong(i)
  return {
    state: 'full',
    libraryTrack: s,
    key: { source: 'library', externalId: s.id },
    title: s.title,
    artist: s.artist,
    album: s.album,
    trackNumber: i + 1,
    durationMs: s.durationMs,
    addedBy: { id: addedBy, username: addedBy },
  }
}

const missing = {
  state: 'none',
  externalRef: { source: 'spotify', externalId: 'x1', title: 'Not Here Yet', artist: 'Mock Artist', durationMs: 180_000 },
  key: { source: 'spotify', externalId: 'x1' },
  title: 'Not Here Yet',
  artist: 'Mock Artist',
  trackNumber: 3,
  durationMs: 180_000,
}

/** A playlist whose songs and sharing the spec can change. */
async function installPlaylist(page: Page, role: Role) {
  const state = {
    role: role as Role | null,
    tracks: [song(0), song(1), missing] as { key: { externalId: string } }[],
    members: [] as { id: string; username: string; role: string }[],
  }
  const summary = () => ({
    id: 'pl-9', source: 'local', externalId: 'pl-9', name: 'Road trip', mode: 'once', coverUrl: '',
    syncEnabled: false, syncIntervalSec: 0, autoDownload: false, lastSyncedAt: 0,
    trackCount: state.tracks.length, ownedCount: 2, totalCount: state.tracks.length,
    role: state.role, ownerId: 'user-owner', ownerName: 'owner',
    canManage: state.role === 'owner', canEdit: state.role !== 'viewer',
    visibility: state.members.length || state.role !== 'owner' ? 'people' : 'private',
  })
  await page.route('**/api/v1/playlists', (r: Route) => r.fulfill(json(state.role ? [summary()] : [])))
  await page.route('**/api/v1/playlists/pl-9', (r: Route) =>
    state.role ? r.fulfill(json({ ...summary(), tracks: state.tracks })) : r.fulfill({ ...json({ error: 'not found' }), status: 404 }),
  )
  await page.route('**/api/v1/playlists/pl-9/tracks/order', (r: Route) => {
    const { order } = r.request().postDataJSON() as { order: { externalId: string }[] }
    state.tracks = order.map((o) => state.tracks.find((t) => t.key.externalId === o.externalId)!)
    return r.fulfill(json({ ok: true }))
  })
  await page.route('**/api/v1/playlists/pl-9/sharing', (r: Route) => {
    if (r.request().method() === 'PUT') {
      const body = r.request().postDataJSON() as { members: { id: string; role: string }[] }
      state.members = body.members.map((m) => ({ ...bob, ...m }))
    }
    return r.fulfill(json({ everyone: false, members: state.members }))
  })
  await page.route('**/api/v1/people', (r: Route) => r.fulfill(json([bob])))
  return state
}

const order = (page: Page) => page.getByRole('main').getByRole('button', { name: /^Move / }).evaluateAll((els) =>
  els.map((e) => e.getAttribute('aria-label')!.replace(/^Move (.*), or drag.*/, '$1')))

test('the owner shares a playlist so someone can edit it', async ({ page }) => {
  await installApiMocks(page, { value: true })
  await installFrameWsMock(page)
  await installLibraryMocks(page, {})
  const state = await installPlaylist(page, 'owner')
  await page.goto('/playlist/pl-9')

  await page.getByRole('main').getByRole('button', { name: 'More options' }).click()
  await page.getByRole('menuitem', { name: 'Share' }).click()
  const dialog = page.getByRole('dialog', { name: 'Share "Road trip"' })
  await dialog.getByRole('button', { name: 'Add bob' }).click()
  await dialog.getByLabel('What bob can do').selectOption('collaborator')
  await dialog.getByRole('button', { name: 'Save' }).click()

  await expect(dialog).toHaveCount(0)
  await expect(page.getByText('Shared with people')).toBeVisible()
  expect(state.members).toEqual([{ ...bob, role: 'collaborator' }])
})

test('a collaborator sees live changes, and loses the playlist when sharing stops', async ({ page }) => {
  await installApiMocks(page, { value: true }, { me: { ...ownerMe, ...bob, isOwner: false } })
  const send = await installFrameWsMock(page)
  await installLibraryMocks(page, {})
  const state = await installPlaylist(page, 'collaborator')
  await page.goto('/playlist/pl-9')
  const main = page.getByRole('main')
  await expect(page.getByTestId('page-hero').getByText('By owner')).toBeVisible()
  await expect(main.getByText('Song 004', { exact: true })).toHaveCount(0)

  state.tracks = [...state.tracks, song(3)]
  await send('playlist.changed', { playlistId: 'pl-9', change: 'songs' })
  await expect(main.getByText('Song 004', { exact: true })).toBeVisible()

  state.role = null
  await send('playlist.changed', { playlistId: 'pl-9', change: 'sharing' })
  await expect(main.getByText('Playlist not found')).toBeVisible()
})

test('on a phone, songs move from a menu and titles stay readable', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await installApiMocks(page, { value: true })
  await installFrameWsMock(page)
  await installLibraryMocks(page, {})
  await installPlaylist(page, 'owner')
  await page.goto('/playlist/pl-9')
  await expect.poll(() => order(page)).toEqual(['Song 001', 'Song 002', 'Not Here Yet'])

  const main = page.getByRole('main')
  for (const title of ['Song 001', 'Not Here Yet']) {
    const box = await main.getByText(title, { exact: true }).boundingBox()
    expect(box!.width, title).toBeGreaterThan(60)
  }
  await expect(main.getByRole('button', { name: 'Like Not Here Yet', exact: true })).toBeVisible()

  await main.getByRole('button', { name: 'Move Song 002, or drag to reorder', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Move up' }).click()
  await expect.poll(() => order(page)).toEqual(['Song 002', 'Song 001', 'Not Here Yet'])
  await page.reload()
  await expect.poll(() => order(page)).toEqual(['Song 002', 'Song 001', 'Not Here Yet'])
})
