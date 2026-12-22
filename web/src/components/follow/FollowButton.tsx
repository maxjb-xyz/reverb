import { Button } from '../ui/Button'
import { useFollow, useFollowStatus, useUnfollow } from '../../lib/followApi'
import { useToastStore } from '../../lib/toastStore'

/** Follow / Following on an artist page. Hidden when the server can't say. */
export function FollowButton({ source, id, name }: { source: string; id: string; name: string }) {
  const { data, isError } = useFollowStatus(source, id, name)
  const follow = useFollow(source, id)
  const unfollow = useUnfollow()
  const push = useToastStore((s) => s.push)
  if (isError) return null
  const following = data?.following === true
  const toggle = () => {
    if (following && data?.id) unfollow.mutate(data.id, { onError: () => push(`Couldn't unfollow ${name}`, 'error') })
    else follow.mutate(undefined, { onError: () => push(`Couldn't follow ${name}`, 'error') })
  }
  return (
    <Button
      variant="secondary"
      disabled={!data || follow.isPending || unfollow.isPending}
      onClick={toggle}
      aria-label={following ? `Unfollow ${name}` : `Follow ${name}`}
      className={following ? 'text-accent' : undefined}
    >
      {following ? 'Following' : 'Follow'}
    </Button>
  )
}
