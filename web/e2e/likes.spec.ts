import { test, expect, type Page, type Route } from '@playwright/test'
import { installApiMocks, installFrameWsMock, installLibraryMocks, librarySong } from './mocks'

const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })

/** A server that remembers likes. Song ids double as like keys. */
async function installLikes(page: Page, liked: Set<string>) {
  const like = (id: string) => ({
    kind: 'track', key: id, libraryId: id, title: librarySong(Number(id.split('-')[1])).title, likedAt: 1,
    track: librarySong(Number(id.split('-')[1])),
  })
  await page.route('**/api/v1/likes**', (route: Route) => {
    if (route.request().method() === 'PUT') {
      const { libraryId } = route.request().postDataJSON() as { libraryId: string }
      liked.add(libraryId)
      return route.fulfill(json(like(libraryId)))
    }
    const items = [...liked].reverse().map(like)
    return route.fulfill(json({ items, nextCursor: '', total: items.length }))
  })
  await page.route('**/api/v1/likes/track/**', (route: Route) => {
    liked.delete(new URL(route.request().url()).pathname.split('/').pop()!)
    return route.fulfill({ status: 204, body: '' })
  })
  await page.route('**/api/v1/likes/lookup', (route: Route) => {
    const { items } = route.request().postDataJSON() as { items: { id: string; libraryId?: string }[] }
    return route.fulfill(json({ liked: Object.fromEntries(items.filter((i) => i.libraryId && liked.has(i.libraryId)).map((i) => [i.id, i.libraryId])) }))
  })
}

test('likes: a heart fills, shows on Liked Songs, and leaves again', async ({ page }) => {
  const liked = new Set(['song-1'])
  await installApiMocks(page, { value: true })
  const send = await installFrameWsMock(page)
  await installLibraryMocks(page, { songs: 5 })
  await installLikes(page, liked)

  await page.goto('/library?view=songs')
  const main = page.getByRole('main')
  const heart = (n: string) => main.getByRole('button', { name: `Like Song ${n}`, exact: true })
  await expect(heart('002')).toHaveAttribute('aria-pressed', 'true')
  await expect(heart('001')).toHaveAttribute('aria-pressed', 'false')

  await heart('001').click()
  await expect(heart('001')).toHaveAttribute('aria-pressed', 'true')
  await expect.poll(() => [...liked]).toEqual(['song-1', 'song-0'])

  // The same user unlikes a song on another device.
  liked.delete('song-1')
  await send('likes.changed', { resync: false, changes: [{ kind: 'track', key: 'song-1', libraryId: 'song-1', liked: false }] })
  await expect(heart('002')).toHaveAttribute('aria-pressed', 'false')

  await page.goto('/liked')
  await expect(main.getByText('1 song', { exact: true })).toBeVisible()
  await heart('001').click()
  await expect(main.getByText('No liked songs yet')).toBeVisible()
  expect([...liked]).toEqual([])
})
