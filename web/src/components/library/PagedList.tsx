import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { useNavigationType } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { firstPageQuery, PAGE_SIZE, pageQuery, type BrowseFilter, type BrowseKind, type BrowseRow } from '../../lib/browseApi'
import { Button } from '../ui/Button'
import { Skeleton } from '../ui/Skeleton'
import { EmptyState } from '../ui/EmptyState'

type Layout = 'grid' | 'rows'

/** Where a row sits, for actions that need its neighbours. */
export interface RowPlace {
  page: number
  index: number
}

interface PagedListProps<K extends BrowseKind> {
  kind: K
  filter: BrowseFilter
  layout: Layout
  render: (row: BrowseRow<K>, place: RowPlace) => ReactNode
  /** Shown when the list has no rows at all. */
  empty: ReactNode
  /** Shown while the first page loads. */
  loading?: ReactNode
  /** Remember how far the list was scrolled, for the back button. */
  remember?: boolean
  /** Show how many rows there are above the list. */
  noun?: [one: string, many: string]
}

// How far each list had grown and how tall its pages were, kept so the back
// button finds the page as long as it was.
interface Memory {
  pages: number
  width: number
  heights: Map<number, number>
}
const memory = new Map<string, Memory>()
const MAX_MEMORY = 50

function remembered(listKey: string): Memory {
  let m = memory.get(listKey)
  if (!m) {
    m = { pages: 1, width: 0, heights: new Map() }
    memory.set(listKey, m)
    if (memory.size > MAX_MEMORY) memory.delete(memory.keys().next().value!)
  }
  return m
}

/** The element that scrolls el. */
function scrollParent(el: HTMLElement): HTMLElement | null {
  for (let p = el.parentElement; p; p = p.parentElement) {
    if (/(auto|scroll)/.test(getComputedStyle(p).overflowY)) return p
  }
  return null
}

const canObserve = () => typeof IntersectionObserver !== 'undefined'

/** Whether el is on screen or within margin of it. True where that can't be observed. */
function useNear(el: HTMLElement | null, margin: string): boolean {
  const [near, setNear] = useState(() => !canObserve())
  useEffect(() => {
    if (!el || !canObserve()) return
    const io = new IntersectionObserver((entries) => setNear(entries[entries.length - 1].isIntersecting), {
      root: scrollParent(el),
      rootMargin: margin,
    })
    io.observe(el)
    return () => io.disconnect()
  }, [el, margin])
  return near
}

const layoutClass: Record<Layout, string> = {
  grid: 'grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5',
  rows: '',
}

/**
 * PagedList shows a server list of any length. Pages load as the end comes
 * near, or with the "Show more" button. Pages far from the screen are replaced
 * by a box of the same height, so a list of thousands stays light.
 */
export function PagedList<K extends BrowseKind>({ kind, filter, layout, render, empty, loading, remember = false, noun }: PagedListProps<K>) {
  const listKey = JSON.stringify([kind, layout, filter])
  const navType = useNavigationType()
  const [grown, setGrown] = useState(() => {
    const saved = remember && navType === 'POP' ? memory.get(listKey) : undefined
    if (!saved) memory.delete(listKey)
    return { listKey, pages: saved?.pages ?? 1 }
  })
  const wanted = grown.listKey === listKey ? grown.pages : 1

  const rootRef = useRef<HTMLDivElement>(null)
  const [end, setEnd] = useState<HTMLDivElement | null>(null)

  const first = useQuery(firstPageQuery(kind, filter))
  const total = first.data?.total ?? null
  // The list may have got shorter since it grew.
  const pages = total === null ? wanted : Math.max(1, Math.min(wanted, Math.ceil(total / PAGE_SIZE)))
  const last = useQuery(pageQuery(kind, filter, pages - 1))
  const more = !!last.data && (total === null ? last.data.rows.length === PAGE_SIZE : pages * PAGE_SIZE < total)

  const grow = () => setGrown({ listKey, pages: pages + 1 })

  // Watch the end afresh after every page, so each one is added only if the end
  // is still close once the page before it is laid out.
  useEffect(() => {
    if (!end || !more || !canObserve()) return
    const io = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) setGrown({ listKey, pages: pages + 1 })
      },
      { root: scrollParent(end), rootMargin: '800px 0px' },
    )
    io.observe(end)
    return () => io.disconnect()
  }, [end, more, pages, listKey])

  useEffect(() => {
    if (remember) remembered(listKey).pages = pages
  }, [remember, listKey, pages])

  // A new sort or filter is a new list: start at its top.
  const shown = useRef(listKey)
  useEffect(() => {
    if (shown.current === listKey) return
    shown.current = listKey
    const root = rootRef.current
    const scroller = root && scrollParent(root)
    if (!root || !scroller) return
    const above = root.getBoundingClientRect().top - scroller.getBoundingClientRect().top
    if (above < 0) scroller.scrollTop += above
  }, [listKey])

  if (first.isError && !first.data) {
    return (
      <EmptyState
        icon="warn"
        title="Couldn't load your library"
        hint="Something went wrong reaching the server. Check your connection and try again."
        action={
          <Button size="sm" variant="secondary" onClick={() => void first.refetch()}>
            Retry
          </Button>
        }
      />
    )
  }
  if (!first.data) return <>{loading ?? <PageSkeleton layout={layout} count={10} />}</>
  if (first.data.rows.length === 0) return <>{empty}</>

  const shownRows = total === null ? null : Math.min(pages * PAGE_SIZE, total)
  return (
    <div ref={rootRef} aria-busy={first.isPlaceholderData || undefined} className={first.isPlaceholderData ? 'opacity-60' : undefined}>
      {noun && total !== null && (
        <p className="mb-3 text-xs text-text-muted" role="status">
          {total.toLocaleString()} {total === 1 ? noun[0] : noun[1]}
        </p>
      )}
      {!first.data.indexed && kind === 'tracks' && (
        <p className="mb-3 text-xs text-text-muted" role="status">
          Your library is still being indexed. Until that is done, songs aren't sorted.
        </p>
      )}
      <div className={layout === 'grid' ? 'space-y-4' : undefined}>
        {Array.from({ length: pages }, (_, page) => (
          <Page
            key={page}
            kind={kind}
            filter={filter}
            listKey={listKey}
            layout={layout}
            page={page}
            count={total === null ? PAGE_SIZE : Math.min(PAGE_SIZE, total - page * PAGE_SIZE)}
            render={render}
          />
        ))}
      </div>
      <div ref={setEnd}>
        {more && (
          <div className="flex flex-col items-center gap-2 py-6">
            {shownRows !== null && (
              <p className="text-xs text-text-muted">
                Showing {shownRows.toLocaleString()} of {total?.toLocaleString()}
              </p>
            )}
            <Button size="sm" variant="secondary" onClick={grow}>
              Show more
            </Button>
          </div>
        )}
      </div>
    </div>
  )
}

interface PageProps<K extends BrowseKind> {
  kind: K
  filter: BrowseFilter
  listKey: string
  layout: Layout
  page: number
  count: number
  render: PagedListProps<K>['render']
}

function Page<K extends BrowseKind>({ kind, filter, listKey, layout, page, count, render }: PageProps<K>) {
  const [el, setEl] = useState<HTMLDivElement | null>(null)
  const near = useNear(el, '100% 0px')
  // Keep a page that holds the keyboard focus, wherever it is.
  const [focused, setFocused] = useState(false)
  const show = near || focused || page === 0
  const { data, isError, refetch } = useQuery({
    ...(page === 0 ? firstPageQuery(kind, filter) : pageQuery(kind, filter, page)),
    enabled: show,
  })

  const ready = show && !!data
  const height = ready ? 0 : knownHeight(listKey, page)
  // Remember how tall the page is while it is on the screen.
  useLayoutEffect(() => {
    if (!el || !ready) return
    const measure = () => {
      const h = el.offsetHeight
      if (h === 0) return
      const m = remembered(listKey)
      if (m.width !== el.offsetWidth) {
        m.width = el.offsetWidth // other pages were measured at another width
        m.heights.clear()
      }
      m.heights.set(page, h)
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [el, ready, listKey, page])

  return (
    <div
      ref={setEl}
      data-testid="list-page"
      data-shown={show}
      onFocus={() => setFocused(true)}
      onBlur={(e) => setFocused(e.currentTarget.contains(e.relatedTarget))}
      style={height === 0 ? undefined : { height, overflow: 'hidden' }}
    >
      {ready ? (
        <div className={layoutClass[layout]}>{data.rows.map((row, index) => render(row, { page, index }))}</div>
      ) : isError ? (
        <div className="flex flex-wrap items-center justify-center gap-3 py-8 text-sm text-text-secondary" role="alert">
          Couldn't load this part of the list.
          <Button size="sm" variant="secondary" onClick={() => void refetch()}>
            Retry
          </Button>
        </div>
      ) : show || height === 0 ? (
        <PageSkeleton layout={layout} count={count} />
      ) : null}
    </div>
  )
}

/** A page's last height, or else that of another full page of the same list. */
function knownHeight(listKey: string, page: number): number {
  const heights = memory.get(listKey)?.heights
  return heights?.get(page) ?? heights?.get(0) ?? 0
}

function PageSkeleton({ layout, count }: { layout: Layout; count: number }) {
  return (
    <div className={layoutClass[layout]} aria-hidden="true">
      {Array.from({ length: count }, (_, i) =>
        layout === 'grid' ? (
          <div key={i} className="space-y-2 rounded-lg bg-raised p-3">
            <Skeleton className="aspect-square w-full" />
            <Skeleton className="h-3 w-3/4" />
            <Skeleton className="h-2 w-1/2" />
          </div>
        ) : (
          <div key={i} className="flex items-center gap-3 p-2">
            <Skeleton className="h-10 w-10 flex-none" />
            <Skeleton className="h-3 w-1/2" />
          </div>
        ),
      )}
    </div>
  )
}
