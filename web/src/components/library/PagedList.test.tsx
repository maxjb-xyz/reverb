import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useState } from 'react'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createMemoryRouter, Outlet, RouterProvider } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { BrowseFilter } from '../../lib/browseApi'
import { fakeLibrary } from '../../test/fakeLibrary'
import { makeAlbum } from '../../test/factories'
import { PagedList } from './PagedList'

const manyAlbums = (n: number) => Array.from({ length: n }, (_, i) => makeAlbum({ id: `al${i}`, name: `Album ${String(i).padStart(5, '0')}` }))

let lib: ReturnType<typeof fakeLibrary>
let qc: QueryClient
beforeEach(() => {
  lib = fakeLibrary({ albums: manyAlbums(150) })
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 30_000 } } })
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function List({ filter = { sort: 'added' } }: { filter?: BrowseFilter }) {
  return (
    <div style={{ overflowY: 'auto' }} data-testid="scroller">
      <PagedList
        kind="albums"
        filter={filter}
        layout="rows"
        remember
        noun={['album', 'albums']}
        empty={<p>Empty</p>}
        render={(a) => <button key={a.id}>{a.name}</button>}
      />
    </div>
  )
}

// Arrives at the list by a link: only the back button brings back an old length.
async function show(ui = <List />) {
  const router = createMemoryRouter(
    [{ element: <Outlet />, children: [{ path: '/', element: ui }, { path: '/away', element: <p>Away</p> }] }],
    { initialEntries: ['/away'] },
  )
  const result = render(
    <QueryClientProvider client={qc}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  await act(() => router.navigate('/'))
  return { router, ...result }
}

const names = () => screen.getAllByRole('button').map((b) => b.textContent).filter((n) => n?.startsWith('Album'))

/** An IntersectionObserver the test drives: scrollTo says which elements are near. */
function fakeViewport() {
  const observers = new Set<{ el: Element; cb: IntersectionObserverCallback }>()
  let near: (el: Element) => boolean = () => false
  const tell = (o: { el: Element; cb: IntersectionObserverCallback }) =>
    o.cb([{ isIntersecting: near(o.el), target: o.el } as unknown as IntersectionObserverEntry], {} as IntersectionObserver)
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      mine: { el: Element; cb: IntersectionObserverCallback }[] = []
      cb: IntersectionObserverCallback
      constructor(cb: IntersectionObserverCallback) {
        this.cb = cb
      }
      observe(el: Element) {
        const o = { el, cb: this.cb }
        this.mine.push(o)
        observers.add(o)
        queueMicrotask(() => observers.has(o) && act(() => tell(o)))
      }
      disconnect() {
        this.mine.forEach((o) => observers.delete(o))
      }
    },
  )
  return {
    scrollTo(fn: (el: Element) => boolean) {
      near = fn
      act(() => [...observers].forEach(tell))
    },
  }
}
const pageNo = (el: Element) =>
  el.getAttribute('data-testid') === 'list-page' ? [...el.parentElement!.children].indexOf(el) : -1

describe('PagedList', () => {
  it('shows a page, and the next with the button, until there are no more', async () => {
    await show()
    await screen.findByText('Album 00059')
    expect(screen.getByText('150 albums')).toBeInTheDocument()
    expect(screen.getByText('Showing 60 of 150')).toBeInTheDocument()
    expect(screen.queryByText('Album 00060')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Show more' }))
    await screen.findByText('Album 00119')
    fireEvent.click(screen.getByRole('button', { name: 'Show more' }))
    await screen.findByText('Album 00149')
    expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument()
    expect(names()).toHaveLength(150)
    expect(lib.queries('albums')).toEqual(['sort=added&limit=60', 'sort=added&limit=60&offset=60', 'sort=added&limit=60&offset=120'])
  })

  it('without a total, stops at the first page that is not full', async () => {
    const real = lib.fetch.getMockImplementation()!
    lib.fetch.mockImplementation(async (u) => {
      const res = await real(u)
      return new Response(await res.text(), { status: res.status, headers: { 'X-Library-Source': 'library' } })
    })
    await show()
    await screen.findByText('Album 00000')
    fireEvent.click(await screen.findByRole('button', { name: 'Show more' }))
    await screen.findByText('Album 00119')
    fireEvent.click(await screen.findByRole('button', { name: 'Show more' }))
    await screen.findByText('Album 00149')
    expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument()
  })

  it('offers a retry when a later page fails', async () => {
    await show()
    await screen.findByText('Album 00059')
    lib.other.albums = 500
    fireEvent.click(screen.getByRole('button', { name: 'Show more' }))
    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't load this part of the list.")
    expect(screen.getByText('Album 00000')).toBeInTheDocument()
    delete lib.other.albums
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Album 00119')).toBeInTheDocument()
  })

  it('loads more as the end comes near, and drops pages far from the screen', async () => {
    lib.rows.albums = manyAlbums(10_000)
    const view = fakeViewport()
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(3000)
    await show()
    await screen.findByText('Album 00059')
    // The end is near: pages are added one after another until it isn't.
    view.scrollTo((el) => pageNo(el) >= 0 || screen.queryAllByTestId('list-page').length < 20)
    await waitFor(() => expect(screen.getAllByTestId('list-page')).toHaveLength(20), { timeout: 10_000 })
    await screen.findByText('Album 01199')

    view.scrollTo((el) => pageNo(el) === 10)
    expect(names()).toHaveLength(120) // the first page and the one on screen
    const pages = screen.getAllByTestId('list-page')
    expect(pages[5]).toBeEmptyDOMElement()
    expect(pages[5]).toHaveStyle({ height: '3000px' })
    expect(screen.getByText('Album 00600')).toBeInTheDocument()
  })

  it('refreshes in place when the library changes', async () => {
    await show()
    await screen.findByText('Album 00059')
    fireEvent.click(screen.getByRole('button', { name: 'Show more' }))
    await screen.findByText('Album 00119')
    const scroller = screen.getByTestId('scroller')
    scroller.scrollTop = 900
    const page = screen.getAllByTestId('list-page')[1]

    lib.rows.albums = [makeAlbum({ id: 'new', name: 'Album new' }), ...lib.rows.albums]
    await act(() => qc.invalidateQueries({ queryKey: ['library'] }))
    expect(await screen.findByText('Album new')).toBeInTheDocument()
    expect(screen.getByText('151 albums')).toBeInTheDocument()
    expect(names()).toHaveLength(120)
    expect(screen.getAllByTestId('list-page')[1]).toBe(page)
    expect(scroller.scrollTop).toBe(900)
  })

  it('has as many pages as before after going back, and starts over otherwise', async () => {
    const { router } = await show()
    await screen.findByText('Album 00059')
    fireEvent.click(screen.getByRole('button', { name: 'Show more' }))
    await screen.findByText('Album 00119')
    await act(() => router.navigate('/away'))
    expect(screen.getByText('Away')).toBeInTheDocument()
    await act(() => router.navigate(-1))
    expect(names()).toHaveLength(120)

    await act(() => router.navigate('/away'))
    await act(() => router.navigate('/'))
    expect(names()).toHaveLength(60)
  })

  it('keeps the old rows up while a new order loads, then starts at its top', async () => {
    function Sorted() {
      const [sort, setSort] = useState<'added' | 'title'>('added')
      return (
        <>
          <button onClick={() => setSort('title')}>By title</button>
          <List filter={{ sort }} />
        </>
      )
    }
    lib.rows.albums = manyAlbums(150).reverse()
    await show(<Sorted />)
    await screen.findByText('Album 00149')
    fireEvent.click(screen.getByRole('button', { name: 'Show more' }))
    await screen.findByText('Album 00030')

    let release = () => {}
    const real = lib.fetch.getMockImplementation()!
    lib.fetch.mockImplementationOnce(async (u) => {
      await new Promise<void>((r) => { release = r })
      return real(u)
    })
    fireEvent.click(screen.getByRole('button', { name: 'By title' }))
    expect(names()[0]).toBe('Album 00149')
    release()
    await screen.findByText('Album 00000')
    expect(names()).toHaveLength(60)
  })

  it('says so when the list is empty or cannot be loaded', async () => {
    lib.rows.albums = []
    const { unmount } = await show()
    expect(await screen.findByText('Empty')).toBeInTheDocument()
    unmount()
    qc.clear()
    lib.other.albums = 502
    await show()
    expect(await screen.findByText("Couldn't load your library")).toBeInTheDocument()
  })
})
