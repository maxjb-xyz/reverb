import { test, expect, type Page } from '@playwright/test'
import { installApiMocks, installLibraryMocks, installWsMock } from './mocks'

async function boot(page: Page) {
  // Tall enough that toasts never cover a song, which would make Playwright
  // scroll, and scrolling closes a menu.
  await page.setViewportSize({ width: 1280, height: 1200 })
  await installApiMocks(page, { value: true })
  await installWsMock(page)
  await installLibraryMocks(page, { songs: 6 })
  await page.goto('/library?view=songs')
  await expect(page.getByRole('main').getByText('6 songs')).toBeVisible()
}

/** Picks an action from the More menu of a song in the list. */
async function pick(page: Page, song: string, action: string) {
  await page.getByRole('main').getByRole('button', { name: `More for ${song}`, exact: true }).click()
  await page.getByRole('menuitem', { name: action, exact: true }).click()
}

const playing = (page: Page, title: string) =>
  expect(page.getByTestId('player-bar').getByText(title, { exact: true })).toBeVisible()

test('Play next and Add to queue put songs where they say', async ({ page }) => {
  await boot(page)
  // Start a queue of one song, so the order is only what the menu makes it.
  await pick(page, 'Song 001', 'Play next')
  await playing(page, 'Song 001')
  await pick(page, 'Song 004', 'Add to queue')
  await pick(page, 'Song 005', 'Add to queue')
  await pick(page, 'Song 003', 'Play next')
  await expect(page.getByText('Playing next: "Song 003"')).toBeVisible()

  const next = page.getByTestId('player-bar').getByRole('button', { name: 'Next', exact: true })
  for (const title of ['Song 003', 'Song 004', 'Song 005']) {
    await next.click()
    await playing(page, title)
  }
})

test('Play next also comes next while shuffling', async ({ page }) => {
  await boot(page)
  await page.getByRole('main').getByText('Song 001', { exact: true }).dblclick()
  await playing(page, 'Song 001')
  await page.getByTestId('player-bar').getByRole('button', { name: 'Shuffle' }).click()
  await pick(page, 'Song 006', 'Play next')
  await pick(page, 'Song 002', 'Play next')

  const next = page.getByTestId('player-bar').getByRole('button', { name: 'Next', exact: true })
  await next.click()
  await playing(page, 'Song 002')
  await next.click()
  await playing(page, 'Song 006')
})

test('the player bar has room for the title and all controls from 768 px', async ({ page }) => {
  await boot(page)
  await page.getByRole('main').getByText('Song 001', { exact: true }).dblclick()
  const bar = page.getByTestId('player-bar')
  await bar.getByRole('button', { name: 'Sleep timer' }).click()
  await page.getByRole('menuitem', { name: '1 hour' }).click()
  for (const width of [768, 1024, 1280]) {
    await page.setViewportSize({ width, height: 800 })
    const title = await bar.getByText('Song 001', { exact: true }).boundingBox()
    expect(title!.width, `title at ${width}`).toBeGreaterThan(50)
    // No two controls overlap.
    const boxes = await bar.getByRole('button').evaluateAll((els) =>
      els
        .map((e) => ({ name: e.getAttribute('aria-label') ?? e.textContent, r: e.getBoundingClientRect() }))
        .filter(({ r }) => r.width > 0)
        .map(({ name, r }) => ({ name, left: r.left, right: r.right, top: r.top, bottom: r.bottom })),
    )
    for (const [i, a] of boxes.entries()) {
      for (const b of boxes.slice(i + 1)) {
        const apart = a.right <= b.left + 1 || b.right <= a.left + 1 || a.bottom <= b.top + 1 || b.bottom <= a.top + 1
        expect(apart, `${a.name} and ${b.name} at ${width}`).toBe(true)
      }
    }
  }
})

test('the phone player shows the title in full next to its buttons', async ({ page }) => {
  await boot(page)
  await page.getByRole('main').getByText('Song 001', { exact: true }).dblclick()
  await playing(page, 'Song 001')
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('button', { name: 'Expand player' }).click()
  const sheet = page.getByTestId('now-playing-overlay')
  const title = sheet.getByText('Song 001', { exact: true })
  expect((await title.boundingBox())!.width).toBeGreaterThan(200)
  for (const name of ['Add to playlist', 'Song radio', 'Sleep timer', 'Queue']) {
    await expect(sheet.getByRole('button', { name, exact: true })).toBeInViewport()
  }
})
