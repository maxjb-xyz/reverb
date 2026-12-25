import { useState } from 'react'
import { OfflineButton } from '../components/OfflineButton'
import { Button, EmptyState, Icon, Skeleton } from '../components/ui'
import { LikedCover } from '../components/ui/LikedCover'
import { PageHero, StickyHeroBar } from '../components/ui/PageHero'
import { TrackRow } from '../components/ui/TrackRow'
import { useLikes } from '../lib/likesStore'
import { usePlayer } from '../lib/playerStore'
import { useDocumentTitle } from '../lib/useDocumentTitle'
import { useWindowedRows } from '../lib/useWindowedRows'

const ROW = 56

/** Liked Songs: everything with a heart, newest first. */
export default function Liked() {
  useDocumentTitle('Liked Songs')
  const all = useLikes((s) => s.tracks)
  const error = useLikes((s) => s.error)
  const load = useLikes((s) => s.load)
  const playTrackList = usePlayer((s) => s.playTrackList)
  const playAll = usePlayer((s) => s.playAll)
  const shuffleAll = usePlayer((s) => s.shuffleAll)
  const current = usePlayer((s) => s.current)
  const playing = usePlayer((s) => s.playing)
  const [query, setQuery] = useState('')
  const [heroGone, setHeroGone] = useState(false)

  const q = query.trim().toLowerCase()
  const shown = (all ?? []).filter((t) => !q || [t.title, t.artist, t.album].some((f) => f?.toLowerCase().includes(q)))
  const playable = shown.filter((t) => !t.missing)
  const { ref, start, end } = useWindowedRows(shown.length, ROW)

  if (!all) {
    if (error) {
      return (
        <EmptyState icon="warn" title="Couldn't load your liked songs" hint="Check your connection and try again."
          action={<Button size="sm" variant="secondary" onClick={() => void load()}>Retry</Button>} />
      )
    }
    return (
      <div className="space-y-6" data-testid="liked-skeleton">
        <Skeleton className="h-40 w-40" />
        <Skeleton className="h-10 w-72" />
      </div>
    )
  }

  const count = `${all.length.toLocaleString()} ${all.length === 1 ? 'song' : 'songs'}`
  return (
    <div className="space-y-6">
      <PageHero onVisibleChange={(v) => setHeroGone(!v)}>
        <header className="relative z-10 flex items-end gap-4 pt-2 sm:gap-6">
          <LikedCover className="h-28 w-28 !aspect-auto shadow-cover sm:h-44 sm:w-44" />
          <div className="min-w-0 pb-1">
            <span className="text-xs font-semibold uppercase tracking-widest text-text-muted">Playlist</span>
            <h1 className="truncate text-3xl font-black leading-tight tracking-tight text-text-primary sm:text-4xl">Liked Songs</h1>
            <p className="mt-1 text-sm text-text-secondary">{count}</p>
            <div className="mt-4 flex flex-wrap items-center gap-3">
              <Button variant="primary" onClick={() => playAll(playable)} disabled={!playable.length} aria-label="Play Liked Songs">
                <Icon name="play" className="mr-1 h-5 w-5" />
                Play
              </Button>
              <Button onClick={() => shuffleAll(playable)} disabled={!playable.length} className="gap-2">
                <Icon name="shuffle" className="h-4 w-4" />
                Shuffle
              </Button>
              <OfflineButton listKey="likes" name="Liked Songs" tracks={all.filter((t) => !t.missing)} />
            </div>
          </div>
        </header>
      </PageHero>
      <StickyHeroBar visible={heroGone} title="Liked Songs" onPlay={() => playAll(playable)} playDisabled={!playable.length} playLabel="Play Liked Songs" />

      {all.length === 0 ? (
        <EmptyState icon="heart" title="No liked songs yet" hint="Tap the heart on any song in your library to keep it here." />
      ) : (
        <>
          <label className="flex h-9 w-full items-center gap-2 rounded-full bg-input px-3 focus-within:ring-2 focus-within:ring-accent sm:w-64">
            <Icon name="search" className="h-3.5 w-3.5 flex-none text-text-secondary" />
            <input type="search" aria-label="Filter liked songs" placeholder="Filter liked songs" value={query} onChange={(e) => setQuery(e.target.value)}
              className="w-full min-w-0 bg-transparent text-sm text-text-primary outline-none placeholder:text-text-secondary" />
          </label>
          {shown.length === 0 && <EmptyState icon="search" title="No matches" hint={`No liked song matches "${query.trim()}".`} />}
          <div ref={ref} data-testid="liked-tracks" className="relative" style={{ height: shown.length * ROW }}>
            <div className="absolute inset-x-0" style={{ transform: `translateY(${start * ROW}px)` }}>
              {shown.slice(start, end).map((t, k) => {
                const active = current?.id === t.id || (!!t.catalogId && current?.id === t.catalogId)
                return (
                  <div key={t.catalogId ?? t.id} className="overflow-hidden" style={{ height: ROW }}>
                    <TrackRow
                      track={t}
                      index={start + k}
                      active={active}
                      playing={active ? playing : undefined}
                      onPlay={() => { if (!t.missing) playTrackList(playable, playable.indexOf(t)) }}
                      unavailable={t.missing}
                      caption={t.missing ? 'No longer in your library' : undefined}
                      rightWidth="0px"
                    />
                  </div>
                )
              })}
            </div>
          </div>
        </>
      )}
    </div>
  )
}
