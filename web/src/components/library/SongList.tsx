import type { ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { queueAround, type BrowseFilter } from '../../lib/browseApi'
import { usePlayer } from '../../lib/playerStore'
import type { PlayContext } from '../../lib/playContext'
import { TrackRow } from '../ui/TrackRow'
import { PagedList } from './PagedList'

interface SongListProps {
  filter: BrowseFilter
  empty: ReactNode
  /** Where plays from this list come from; by default the page's own. */
  context?: PlayContext
}

/** Every song that fits a filter. Playing one queues the songs around it. */
export function SongList({ filter, empty, context }: SongListProps) {
  const qc = useQueryClient()
  const playTrackList = usePlayer((s) => s.playTrackList)
  const currentId = usePlayer((s) => s.current?.id)
  const playing = usePlayer((s) => s.playing)
  return (
    <PagedList
      kind="tracks"
      filter={filter}
      layout="rows"
      remember
      noun={['song', 'songs']}
      empty={empty}
      render={(track, { page, index }) => {
        const active = currentId === track.id
        return (
          <TrackRow
            key={track.id}
            track={track}
            active={active}
            playing={active ? playing : undefined}
            onPlay={() => {
              const { tracks, start } = queueAround(qc, filter, page, index)
              playTrackList(tracks, start, context)
            }}
          />
        )
      }}
    />
  )
}
