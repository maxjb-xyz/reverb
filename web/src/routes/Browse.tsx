import { useState } from 'react'
import { useParams, useSearchParams } from 'react-router-dom'
import { Button, Cover, EmptyState, Icon, Segmented, Select, Skeleton } from '../components/ui'
import { PageHero, StickyHeroBar } from '../components/ui/PageHero'
import { AlbumGrid } from '../components/library/AlbumGrid'
import { SongList } from '../components/library/SongList'
import { RadioButton } from '../components/radio/RadioButton'
import { ApiError } from '../lib/api'
import { getBrowsePage, MAX_QUEUE, useDecades, useGenres, useMoods, type BrowseFilter } from '../lib/browseApi'
import { decadeGroup, genreGroup, moodGroup, type BrowseGroup } from '../lib/browseGroups'
import { SORTS, sortChoice } from '../lib/browseSort'
import { coverUrl } from '../lib/libraryApi'
import { usePlayer } from '../lib/playerStore'
import { useToastStore } from '../lib/toastStore'
import { useAlbumPalette } from '../lib/useAlbumPalette'
import { useDocumentTitle } from '../lib/useDocumentTitle'

const VIEWS: { value: 'albums' | 'songs'; label: string }[] = [
  { value: 'albums', label: 'Albums' },
  { value: 'songs', label: 'Songs' },
]

const SHUFFLED = 200

/** A page for one genre, decade or mood: /browse/:kind/:key. */
export default function Browse() {
  const { kind = '', key = '' } = useParams()
  if (kind === 'genre') return <GenrePage key={key} id={key} />
  if (kind === 'decade') return <DecadePage key={key} id={key} />
  if (kind === 'mood') return <MoodPage key={key} id={key} />
  return <NotFound />
}

function NotFound() {
  return <EmptyState icon="music" title="Not in your library" hint="There are no songs for this in your library." />
}

function GenrePage({ id }: { id: string }) {
  const q = useGenres()
  const found = q.data?.find((g) => g.key === id)
  return <GroupPage group={found && genreGroup(found)} loading={q.isLoading} error={q.error} retry={() => void q.refetch()} />
}

function DecadePage({ id }: { id: string }) {
  const q = useDecades()
  const found = q.data?.find((d) => String(d.decade) === id)
  return <GroupPage group={found && decadeGroup(found)} loading={q.isLoading} error={q.error} retry={() => void q.refetch()} />
}

function MoodPage({ id }: { id: string }) {
  const q = useMoods()
  const found = q.data?.find((m) => m.key === id)
  return <GroupPage group={found && moodGroup(found)} loading={q.isLoading} error={q.error} retry={() => void q.refetch()} />
}

interface GroupPageProps {
  group?: BrowseGroup
  loading: boolean
  error: Error | null
  retry: () => void
}

function GroupPage({ group, loading, error, retry }: GroupPageProps) {
  useDocumentTitle(group?.label ?? 'Browse')
  const [params, setParams] = useSearchParams()
  const view = params.get('view') === 'songs' ? 'songs' : 'albums'
  const sort = sortChoice(view, params.get('sort'))
  const playTrackList = usePlayer((s) => s.playTrackList)
  const push = useToastStore((s) => s.push)
  const [starting, setStarting] = useState(false)
  const [heroGone, setHeroGone] = useState(false)
  const cover = group?.coverArtId ? coverUrl(group.coverArtId, 300) : undefined
  const palette = useAlbumPalette(cover)

  if (loading) {
    return (
      <div className="space-y-6" data-testid="browse-page-skeleton">
        <Skeleton className="h-40 w-40" />
        <Skeleton className="h-10 w-72" />
      </div>
    )
  }
  if (!group && error) {
    if (error instanceof ApiError && error.status === 503) {
      return (
        <EmptyState
          icon="browse"
          title="Your library is still being indexed"
          hint="Genres, decades and moods appear here once that is done."
        />
      )
    }
    return (
      <EmptyState
        icon="warn"
        title="Couldn't load this page"
        hint="Something went wrong reaching the server. Check your connection and try again."
        action={<Button size="sm" variant="secondary" onClick={retry}>Retry</Button>}
      />
    )
  }
  if (!group) return <NotFound />

  async function start(filter: BrowseFilter, limit: number) {
    if (!group || starting) return
    setStarting(true)
    try {
      const { rows } = await getBrowsePage('tracks', { ...filter, ...group.filter }, 0, limit)
      if (rows.length > 0) playTrackList(rows, 0, { kind: 'browse', id: `${group.kind}:${group.key}` })
      else push('No songs to play here', 'error')
    } catch {
      push("Couldn't start playing", 'error')
    } finally {
      setStarting(false)
    }
  }
  const play = () => void start({ sort: 'artist' }, MAX_QUEUE)

  const set = (name: string, value: string) =>
    setParams((p) => {
      if (name === 'view') p.delete('sort')
      p.set(name, value)
      return p
    }, { replace: true })
  const filter = { ...sort.filter, ...group.filter }
  const empty = <EmptyState icon="music" title={view === 'albums' ? 'No albums here' : 'No songs here'} />

  return (
    <div className="space-y-6">
      <PageHero rgb={palette?.rgb} onVisibleChange={(v) => setHeroGone(!v)}>
        <header className="relative z-10 flex flex-col gap-4 pt-2 sm:flex-row sm:items-end sm:gap-6">
          <Cover src={cover} alt="" size={160} className="flex-none shadow-cover" />
          <div className="min-w-0 pb-1">
            <span className="text-xs font-semibold uppercase tracking-widest text-text-muted">{group.kindLabel}</span>
            <h1 className="break-words text-4xl font-black leading-tight tracking-tight text-text-primary">{group.label}</h1>
            {group.description && <p className="mt-2 text-sm text-text-secondary">{group.description}</p>}
            <p className="mt-1 text-xs text-text-muted">
              {group.tracks.toLocaleString()} {group.tracks === 1 ? 'song' : 'songs'}
            </p>
            <div className="mt-4 flex flex-wrap items-center gap-3">
              <Button variant="primary" onClick={play} disabled={starting} aria-label={`Play ${group.label}`}>
                <Icon name="play" className="mr-1 h-5 w-5" />
                Play
              </Button>
              <Button onClick={() => void start({ sort: 'random' }, SHUFFLED)} disabled={starting} className="gap-2">
                <Icon name="shuffle" className="h-4 w-4" />
                Shuffle
              </Button>
              {group.kind === 'genre' && <RadioButton seed={{ kind: 'genre', id: group.key }} />}
            </div>
          </div>
        </header>
      </PageHero>
      <StickyHeroBar visible={heroGone} title={group.label} rgb={palette?.rgb} onPlay={play} playDisabled={starting} playLabel={`Play ${group.label}`} />

      <div className="flex flex-wrap items-center justify-between gap-3">
        <Segmented options={VIEWS} value={view} onChange={(v) => set('view', v)} />
        <Select label={`Sort ${view}`} value={sort.value} options={SORTS[view]} onChange={(v) => set('sort', v)} />
      </div>

      {view === 'albums' ? (
        <AlbumGrid filter={filter} empty={empty} />
      ) : (
        <SongList filter={filter} empty={empty} context={{ kind: 'browse', id: `${group.kind}:${group.key}` }} />
      )}
    </div>
  )
}
