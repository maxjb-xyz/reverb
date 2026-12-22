import { useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { useDecades, useGenres, useMoods } from '../../lib/browseApi'
import { decadeGroup, genreGroup, groupColor, groupPath, moodGroup, type BrowseGroup } from '../../lib/browseGroups'
import { coverUrl } from '../../lib/libraryApi'
import { Button } from '../ui/Button'
import { Cover } from '../ui/Cover'
import { Skeleton } from '../ui/Skeleton'

const GENRES_SHOWN = 20
const gridClass = 'grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5'

function Tile({ group }: { group: BrowseGroup }) {
  return (
    <Link
      to={groupPath(group)}
      style={{ background: groupColor(group) }}
      className={[
        'rvb-press relative block h-28 overflow-hidden rounded-lg p-3 hover:brightness-110',
        'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
      ].join(' ')}
    >
      <span className="line-clamp-2 max-w-[75%] break-words text-base font-extrabold leading-tight text-white">{group.label}</span>
      {group.coverArtId && (
        <span aria-hidden="true" className="absolute -bottom-2 -right-3 rotate-[20deg] shadow-cover">
          <Cover src={coverUrl(group.coverArtId, 150)} alt="" size={72} />
        </span>
      )}
    </Link>
  )
}

function Section({ title, groups, footer }: { title: string; groups: BrowseGroup[]; footer?: ReactNode }) {
  if (groups.length === 0) return null
  return (
    <section aria-label={title}>
      <h2 className="mb-3 text-lg font-bold text-text-primary">{title}</h2>
      <div className={gridClass}>
        {groups.map((g) => (
          <Tile key={g.key} group={g} />
        ))}
      </div>
      {footer}
    </section>
  )
}

/**
 * The library's genres, decades and moods as tiles. Shows the fallback when
 * there are none, or none yet because the library is still being indexed.
 */
export function BrowseTiles({ fallback }: { fallback: ReactNode }) {
  const genres = useGenres()
  const decades = useDecades()
  const moods = useMoods()
  const [allGenres, setAllGenres] = useState(false)

  const genreRows = genres.data ?? []
  const decadeRows = decades.data ?? []
  const moodRows = moods.data ?? []
  if (genreRows.length + decadeRows.length + moodRows.length === 0) {
    if (!genres.isLoading && !decades.isLoading) return <>{fallback}</>
    return (
      <div className={gridClass} data-testid="browse-skeleton" aria-hidden="true">
        {Array.from({ length: 10 }, (_, i) => (
          <Skeleton key={i} className="h-28 w-full" />
        ))}
      </div>
    )
  }

  const shown = allGenres ? genreRows : genreRows.slice(0, GENRES_SHOWN)
  return (
    <div className="space-y-8">
      <Section title="Moods" groups={moodRows.map(moodGroup)} />
      <Section
        title="Genres"
        groups={shown.map(genreGroup)}
        footer={
          genreRows.length > GENRES_SHOWN && (
            <Button variant="ghost" size="sm" className="mt-3" aria-expanded={allGenres} onClick={() => setAllGenres((v) => !v)}>
              {allGenres ? 'Show fewer genres' : `Show all ${genreRows.length} genres`}
            </Button>
          )
        }
      />
      <Section title="Decades" groups={decadeRows.map(decadeGroup)} />
    </div>
  )
}
