import type { ReactNode } from 'react'
import { useNavigate } from 'react-router-dom'
import type { BrowseFilter } from '../../lib/browseApi'
import { MediaCard } from '../ui/MediaCard'
import { PagedList } from './PagedList'

/** Every album that fits a filter, as cards. */
export function AlbumGrid({ filter, empty }: { filter: BrowseFilter; empty: ReactNode }) {
  const navigate = useNavigate()
  return (
    <PagedList
      kind="albums"
      filter={filter}
      layout="grid"
      remember
      noun={['album', 'albums']}
      empty={empty}
      render={(al) => (
        <MediaCard
          key={al.id}
          title={al.name}
          subtitle={al.artist}
          coverId={al.coverArtId || undefined}
          rounded="md"
          onClick={() => navigate(`/album/library/${encodeURIComponent(al.id)}`)}
        />
      )}
    />
  )
}
