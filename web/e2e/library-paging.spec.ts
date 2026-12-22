import { test, expect } from '@playwright/test'
import { installApiMocks, installLibraryMocks, installWsMock } from './mocks'

test.beforeEach(async ({ page }) => {
  await installApiMocks(page, { value: true })
  await installWsMock(page)
})

test('library: pages load while scrolling, and Back returns to the same place', async ({ page }) => {
  const asked = await installLibraryMocks(page, { albums: 200 })
  await page.route('**/api/v1/coverage/**', (r) => r.fulfill({ status: 404, body: '{}' }))
  await page.goto('/library?view=albums')
  const main = page.getByRole('main')
  await expect(main.getByText('200 albums')).toBeVisible()
  await expect(main.getByRole('button', { name: 'Album 001' })).toBeVisible()
  await expect(main.getByRole('button', { name: 'Album 200' })).toHaveCount(0)

  // Scroll to the very end, page by page.
  await expect(async () => {
    await main.evaluate((el) => el.scrollTo(0, el.scrollHeight))
    await expect(main.getByRole('button', { name: 'Album 200' })).toBeInViewport({ timeout: 300 })
  }).toPass()

  // Every page was asked for once.
  const pages = asked.filter((u) => u.startsWith('/api/v1/library/albums') && u.includes('limit=60'))
  expect(pages.map((u) => Number(new URL(u, 'http://x').searchParams.get('offset') ?? 0))).toEqual([0, 60, 120, 180])

  const top = await main.evaluate((el) => el.scrollTop)
  await main.getByRole('button', { name: 'Album 200' }).click()
  await expect(page).toHaveURL(/\/album\/library\/album-199/)
  await page.goBack()
  await expect(main.getByRole('button', { name: 'Album 200' })).toBeInViewport()
  expect(Math.abs((await main.evaluate((el) => el.scrollTop)) - top)).toBeLessThan(5)
})

test('library: the filter searches the whole library, not only loaded songs', async ({ page }) => {
  await installLibraryMocks(page, { songs: 300 })
  await page.goto('/library?view=songs')
  const main = page.getByRole('main')
  await expect(main.getByText('300 songs')).toBeVisible()
  await main.getByPlaceholder('Filter songs').fill('song 299')
  await expect(main.getByText('1 song', { exact: true })).toBeVisible()
  await expect(main.getByText('Song 299', { exact: true })).toBeVisible()
  await expect(main.getByText('Song 001', { exact: true })).toHaveCount(0)
})

test('cards in a grid row keep their covers in line', async ({ page }) => {
  await installLibraryMocks(page, {})
  const album = (id: string, artist: string) => ({ id, name: id, artist, artistId: 'a', year: 2000, songCount: 1, coverArtId: '' })
  await page.route('**/api/v1/library/albums?**', (r) =>
    r.fulfill({
      status: 200,
      contentType: 'application/json',
      headers: { 'X-Total-Count': '2' },
      body: JSON.stringify([album('One', 'Short'), album('Two', 'A name so long that it needs a second line on the card')]),
    }),
  )
  await page.goto('/library?view=albums')
  const covers = page.getByRole('main').getByTestId('mediacard-cover')
  await expect(covers).toHaveCount(2)
  const [a, b] = [await covers.nth(0).boundingBox(), await covers.nth(1).boundingBox()]
  expect(Math.abs(a!.y - b!.y)).toBeLessThan(1)
})
