import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import { LikedSongsArt } from '../components/LikedSongsEntry'
import { MenuItem } from '../components/MenuItem'
import { PortalMenu } from '../components/PortalMenu'
import { DownloadAction } from '../components/download/DownloadAction'
import { Button, EmptyState, Icon, IconButton, Skeleton } from '../components/ui'
import { PageHero, StickyHeroBar } from '../components/ui/PageHero'
import { TrackRow } from '../components/ui/TrackRow'
import { getLikes } from '../lib/likesApi'
import type { Like, LikeRef, LikesPage } from '../lib/likesApi'
import { refKey, seedLikes, useLikes } from '../lib/likesStore'
import { getPlayContext } from '../lib/playContext'
import { isRemote } from '../lib/playbackSession'
import { usePlayer } from '../lib/playerStore'
import { addToQueue, playNext } from '../lib/queueActions'
import { useToastStore } from '../lib/toastStore'
import type { Track } from '../lib/types'
import { useDocumentTitle } from '../lib/useDocumentTitle'

const CONTEXT = { kind: 'liked' }
const PAGE = 200
/** The most the server gives at once; used to fetch the rest for the player. */
const BULK = 1000

/** The rest of the list after `cursor`, for the player. */
async function restOfList(cursor: string): Promise<Like[]> {
  const out: Like[] = []
  while (cursor) {
    const page = await getLikes('track', cursor, BULK)
    seedLikes(page.items)
    out.push(...page.items)
    cursor = page.nextCursor
  }
  return out
}

const playable = (likes: Like[]): Track[] => likes.flatMap((l) => (l.track ? [l.track] : []))

/** The like without what the server adds, to like it again. */
const refOf = (l: Like): LikeRef => ({
  kind: l.kind,
  libraryId: l.libraryId,
  source: l.source,
  externalId: l.externalId,
  title: l.title,
  artist: l.artist,
  album: l.album,
  isrc: l.isrc,
  durationMs: l.durationMs,
  coverUrl: l.coverUrl,
})

/** What to show for a liked song that is not in the library (yet). */
function placeholder(l: Like): Track {
  return {
    id: '',
    title: l.title,
    artist: l.artist ?? '',
    artistId: '',
    album: l.album ?? '',
    albumId: '',
    coverArtId: l.coverArtId ?? '',
    trackNumber: 0,
    discNumber: 0,
    durationMs: l.durationMs ?? 0,
    bitRate: 0,
    suffix: '',
    contentType: '',
    isrc: l.isrc,
  }
}

export default function LikedSongs() {
  useDocumentTitle('Liked Songs')
  const qc = useQueryClient()
  const playTrackList = usePlayer((s) => s.playTrackList)
  const current = usePlayer((s) => s.current)
  const playing = usePlayer((s) => s.playing)
  const shuffle = usePlayer((s) => s.shuffle)
  const toggleShuffle = usePlayer((s) => s.toggleShuffle)
  const push = useToastStore((s) => s.push)
  const [heroGone, setHeroGone] = useState(false)

  const list = useInfiniteQuery({
    queryKey: ['likes', 'track'],
    queryFn: async ({ pageParam }): Promise<LikesPage> => {
      const page = await getLikes('track', pageParam, PAGE)
      seedLikes(page.items)
      return page
    },
    initialPageParam: '',
    getNextPageParam: (last) => last.nextCursor || undefined,
  })
  const { hasNextPage, isFetchingNextPage, isFetchNextPageError, fetchNextPage } = list

  // A song unliked here leaves at once and comes back if that fails.
  const liked = useLikes((s) => s.liked)
  const pages = list.data?.pages
  const { rows, gone } = useMemo(() => {
    const seen = new Set<string>()
    let gone = 0
    const rows = (pages ?? []).flatMap((p) => p.items).filter((l) => {
      if (seen.has(l.key)) return false // a song liked again can sit on two pages
      seen.add(l.key)
      if (liked[refKey(l)] !== null) return true
      gone++
      return false
    })
    return { rows, gone }
  }, [pages, liked])
  const tracks = useMemo(() => playable(rows), [rows])
  const nextCursor = pages?.[pages.length - 1]?.nextCursor ?? ''
  const total = Math.max(rows.length, (pages?.[0]?.total ?? 0) - gone)

  // Load the next page when the end of the list comes near.
  const end = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = end.current
    if (!el || !hasNextPage || isFetchingNextPage || isFetchNextPageError || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver(([e]) => e.isIntersecting && void fetchNextPage(), {
      root: el.closest('main'),
      rootMargin: '800px 0px',
    })
    io.observe(el)
    return () => io.disconnect()
  }, [hasNextPage, isFetchingNextPage, isFetchNextPageError, fetchNextPage])

  const starts = useRef(0)
  async function start(index: number) {
    if (!tracks.length) return
    const run = ++starts.current
    if (!nextCursor) {
      playTrackList(tracks, index, CONTEXT)
      return
    }
    try {
      if (isRemote()) {
        // The other device takes one list, so get all of it first.
        playTrackList([...tracks, ...playable(await restOfList(nextCursor))], index, CONTEXT)
        return
      }
      // Start now with what is loaded and queue the rest when it arrives.
      playTrackList(tracks, index, CONTEXT)
      const rest = playable(await restOfList(nextCursor))
      // Unless something else was started, or the queue cleared, meanwhile.
      const still = run === starts.current && getPlayContext().kind === CONTEXT.kind && usePlayer.getState().queue.length > 0
      if (still) usePlayer.getState().enqueueAll(rest)
    } catch {
      push("Couldn't load all of your liked songs. Only the first ones will play.", 'error')
    }
  }

  function playShuffled() {
    if (!tracks.length) return
    if (!shuffle) toggleShuffle()
    void start(Math.floor(Math.random() * tracks.length))
  }

  async function queueAll(action: (t: Track[]) => void) {
    try {
      action([...tracks, ...(nextCursor ? playable(await restOfList(nextCursor)) : [])])
    } catch {
      push("Couldn't load all of your liked songs. Try again.", 'error')
    }
  }

  if (list.isLoading) {
    return (
      <div className="space-y-6" role="status" aria-label="Loading liked songs">
        <Skeleton className="h-52 w-52" />
        <Skeleton className="h-10 w-72" />
      </div>
    )
  }
  if (list.isError && !pages) {
    return (
      <EmptyState
        icon="warn"
        title="Couldn't load your liked songs"
        hint="Check your connection and try again."
        action={<Button size="sm" onClick={() => void qc.resetQueries({ queryKey: ['likes', 'track'] })}>Retry</Button>}
      />
    )
  }

  const someMissing = rows.some((l) => !l.track)

  return (
    <div className="space-y-6">
      <PageHero onVisibleChange={(v) => setHeroGone(!v)}>
        <header className="relative z-10 flex items-end gap-4 pt-2 sm:gap-6">
          <LikedSongsArt className="h-24 w-24 flex-none text-5xl shadow-cover sm:h-52 sm:w-52 sm:text-8xl" />
          <div className="min-w-0 pb-1">
            <span className="text-xs font-semibold uppercase tracking-widest text-text-muted">Playlist</span>
            <h1 className="truncate text-3xl font-black leading-tight tracking-tight text-text-primary sm:text-4xl">Liked Songs</h1>
            <p className="mt-1 text-xs text-text-muted">
              {total} {total === 1 ? 'song' : 'songs'}
            </p>
            <div className="mt-4 flex flex-wrap items-center gap-3">
              <Button variant="primary" onClick={() => void start(0)} disabled={!tracks.length} aria-label="Play Liked Songs">
                <Icon name="play" className="mr-1 h-5 w-5" />
                Play
              </Button>
              <Button onClick={playShuffled} disabled={!tracks.length} className="gap-2">
                <Icon name="shuffle" className="h-4 w-4" />
                <span className="sr-only sm:not-sr-only">Shuffle</span>
              </Button>
              <QueueAllMenu disabled={!tracks.length} onPick={(action) => void queueAll(action)} />
            </div>
          </div>
        </header>
      </PageHero>
      <StickyHeroBar visible={heroGone} title="Liked Songs" onPlay={() => void start(0)} playDisabled={!tracks.length} playLabel="Play Liked Songs" />

      {rows.length === 0 && !hasNextPage ? (
        <EmptyState icon="heart" title="No liked songs yet" hint="Tap the heart on a song to keep it here." />
      ) : (
        <div data-testid="liked-tracks">
          {rows.map((l, i) => {
            const t = l.track
            const active = !!t && current?.id === t.id
            return (
              // Rows off screen are skipped by the browser, so thousands stay quick.
              <div key={l.key} style={{ contentVisibility: 'auto', containIntrinsicSize: 'auto 56px' }}>
                {t ? (
                  <TrackRow
                    track={t}
                    index={i}
                    active={active}
                    playing={active ? playing : undefined}
                    onPlay={() => void start(tracks.indexOf(t))}
                    rightWidth={someMissing ? '8.5rem' : undefined}
                  />
                ) : (
                  <TrackRow
                    track={placeholder(l)}
                    likeRef={refOf(l)}
                    index={i}
                    coverSrc={l.coverUrl}
                    onPlay={() => push(`"${l.title}" is not in your library yet`, 'info')}
                    caption="Not in your library"
                    rightWidth="8.5rem"
                    right={
                      l.source && l.externalId ? (
                        <DownloadAction
                          result={{
                            source: l.source,
                            externalId: l.externalId,
                            title: l.title,
                            artist: l.artist ?? '',
                            album: l.album ?? '',
                            durationMs: l.durationMs ?? 0,
                            isrc: l.isrc,
                            coverUrl: l.coverUrl,
                            type: 'track',
                          }}
                          onPlay={(id) => playTrackList([{ ...placeholder(l), id }], 0, CONTEXT)}
                        />
                      ) : undefined
                    }
                  />
                )}
              </div>
            )
          })}
        </div>
      )}

      {hasNextPage && (
        <div ref={end} className="flex flex-col items-center gap-2 pb-4">
          {isFetchNextPageError && <p role="alert" className="text-sm text-text-secondary">Couldn't load more songs.</p>}
          <Button size="sm" variant="ghost" disabled={isFetchingNextPage} onClick={() => void fetchNextPage()}>
            {isFetchingNextPage ? 'Loading…' : isFetchNextPageError ? 'Try again' : 'Load more'}
          </Button>
        </div>
      )}
    </div>
  )
}

/** Like QueueMenu, but the songs are fetched only once an action is picked. */
function QueueAllMenu({ disabled, onPick }: { disabled: boolean; onPick: (action: (t: Track[]) => void) => void }) {
  const [open, setOpen] = useState(false)
  const trigger = useRef<HTMLSpanElement>(null)
  const close = useCallback(() => setOpen(false), [])
  const pick = (action: (t: Track[]) => void) => () => {
    close()
    onPick(action)
  }
  return (
    <>
      <span ref={trigger} className="inline-flex">
        <IconButton name="more" label="More for Liked Songs" active={open} disabled={disabled} onClick={() => setOpen((o) => !o)} />
      </span>
      {open && (
        <PortalMenu triggerRef={trigger} onClose={close} label="Options for Liked Songs" keyboard>
          <div className="p-1">
            <MenuItem icon="next" onSelect={pick(playNext)}>Play next</MenuItem>
            <MenuItem icon="queue" onSelect={pick(addToQueue)}>Add to queue</MenuItem>
          </div>
        </PortalMenu>
      )}
    </>
  )
}
