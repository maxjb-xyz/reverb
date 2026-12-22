import { useNavigate } from 'react-router-dom'
import { Button, EmptyState, MediaCard, Skeleton } from '../ui'
import { useFollowing, useUnfollow, type FollowedArtist } from '../../lib/followApi'
import { useDebouncedValue } from '../../lib/useDebouncedValue'
import { useToastStore } from '../../lib/toastStore'
import { NewReleasesRow } from './NewReleasesRow'

const GRID = 'grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5'

/** The Following view of the library: new releases, then the followed artists. */
export function FollowingView({ query }: { query: string }) {
  const navigate = useNavigate()
  const q = useDebouncedValue(query.trim(), 250)
  const { data, isLoading, isError, refetch, hasNextPage, fetchNextPage, isFetchingNextPage } = useFollowing(q)
  const unfollow = useUnfollow()
  const push = useToastStore((s) => s.push)
  const artists = data?.pages.flatMap((p) => p.artists) ?? []

  const open = (a: FollowedArtist) =>
    a.source && a.externalId ? () => navigate(`/artist/${a.source}/${encodeURIComponent(a.externalId!)}`) : undefined

  if (isLoading) {
    return (
      <div className={GRID} data-testid="following-skeleton">
        {Array.from({ length: 10 }).map((_, i) => (
          <Skeleton key={i} className="aspect-square w-full" rounded="full" />
        ))}
      </div>
    )
  }
  if (isError) {
    return (
      <EmptyState
        icon="warn"
        title="Couldn't load the artists you follow"
        hint="Check your connection and try again."
        action={
          <Button size="sm" onClick={() => void refetch()}>
            Retry
          </Button>
        }
      />
    )
  }
  if (artists.length === 0) {
    return q ? (
      <EmptyState icon="search" title="No matches" hint={`You don't follow an artist matching "${q}".`} />
    ) : (
      <EmptyState icon="bell" title="You don't follow anyone yet" hint="Press Follow on an artist's page to hear about their new releases." />
    )
  }
  return (
    <div>
      {!q && <NewReleasesRow />}
      <div className={`rvb-stagger ${GRID}`}>
        {artists.map((a) => (
          <div key={a.id} className="min-w-0 text-center">
            <MediaCard title={a.name} coverSrc={a.coverArtId ? undefined : a.coverUrl} coverId={a.coverArtId} rounded="full" onClick={open(a)} />
            <Button
              size="sm"
              variant="ghost"
              disabled={unfollow.isPending && unfollow.variables === a.id}
              onClick={() => unfollow.mutate(a.id, { onError: () => push(`Couldn't unfollow ${a.name}`, 'error') })}
              aria-label={`Unfollow ${a.name}`}
            >
              Unfollow
            </Button>
          </div>
        ))}
      </div>
      {hasNextPage && (
        <div className="mt-6 text-center">
          <Button disabled={isFetchingNextPage} onClick={() => void fetchNextPage()}>
            {isFetchingNextPage ? 'Loading…' : 'Show more'}
          </Button>
        </div>
      )}
    </div>
  )
}
