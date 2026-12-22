import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Carousel } from '../ui/Carousel'
import { MediaCard } from '../ui/MediaCard'
import { Button } from '../ui/Button'
import { api, ApiError } from '../../lib/api'
import { useAuthStore } from '../../lib/authStore'
import { postBatchDownload } from '../../lib/downloadApi'
import { useDownloads } from '../../lib/downloadStore'
import { postRequest, useRequestStore } from '../../lib/requestApi'
import { useToastStore } from '../../lib/toastStore'
import { releaseDateLabel, useFollowedReleases, type FollowedRelease } from '../../lib/followApi'
import type { AlbumDetail } from '../../lib/types'

/**
 * "New releases from artists you follow". Hidden while there are none; it never
 * gets music by itself, each card has its own Download or Request.
 */
export function NewReleasesRow() {
  const navigate = useNavigate()
  const { data: releases } = useFollowedReleases()
  if (!releases || releases.length === 0) return null
  return (
    <div className="mb-8" data-testid="new-releases-row">
      <Carousel title="New releases from artists you follow">
        {releases.map((r) => (
          <div key={`${r.source}:${r.externalId}`} className="min-w-0">
            <MediaCard
              title={r.name}
              subtitle={[r.artist, r.kind === 'single' ? 'Single' : '', releaseDateLabel(r.releaseDate)].filter(Boolean).join(' · ')}
              coverSrc={r.coverUrl || undefined}
              coverId={r.libraryAlbumId}
              coverage={{ state: r.state, owned: r.ownedCount, total: r.totalTracks }}
              onClick={() =>
                navigate(r.state === 'full' && r.libraryAlbumId ? `/album/library/${r.libraryAlbumId}` : `/album/${r.source}/${encodeURIComponent(r.externalId)}`)
              }
            />
            <div className="mt-2 flex h-8 items-center px-3 text-xs text-text-secondary">
              <ReleaseAction release={r} />
            </div>
          </div>
        ))}
      </Carousel>
    </div>
  )
}

/** What the library has of a release, or the way to get it that the user is allowed. */
function ReleaseAction({ release: r }: { release: FollowedRelease }) {
  const canDownload = useAuthStore((s) => s.can('auto_approve'))
  const canRequest = useAuthStore((s) => s.can('request'))
  const push = useToastStore((s) => s.push)
  const request = useRequestStore((s) => s.byExternal(r.source, r.externalId))
  const [busy, setBusy] = useState(false)
  // The tracks this card started downloading.
  const [started, setStarted] = useState<string[]>([])
  const progress = useDownloads((s) => {
    if (started.length === 0) return ''
    const jobs = Object.values(s.jobs).filter((j) => j.source === r.source && started.includes(j.externalId))
    if (jobs.some((j) => j.status === 'queued' || j.status === 'running')) return 'Downloading…'
    if (jobs.some((j) => j.status === 'failed' || j.status === 'canceled')) return ''
    return jobs.length > 0 ? 'Downloaded' : 'Downloading…'
  })

  if (r.state === 'full') return <span>In your library</span>
  if (progress) return <span role="status">{progress}</span>

  async function download() {
    setBusy(true)
    try {
      const album = await api.get<AlbumDetail>(`/album/${encodeURIComponent(r.source)}/${encodeURIComponent(r.externalId)}`)
      const missing = album.tracks.flatMap((t) => (t.state === 'none' && t.externalRef ? [t.externalRef] : []))
      if (missing.length === 0) {
        push(album.tracks.length ? `${r.name} is already in your library` : `${r.name} has no tracks yet`, 'info')
        return
      }
      const jobs = await postBatchDownload(missing)
      for (const j of jobs) useDownloads.getState().upsert(j)
      setStarted(missing.map((t) => t.externalId))
    } catch {
      push(`Couldn't download ${r.name}`, 'error')
    } finally {
      setBusy(false)
    }
  }

  async function ask() {
    setBusy(true)
    try {
      const req = await postRequest({
        kind: 'album',
        source: r.source,
        externalId: r.externalId,
        title: r.name,
        artist: r.artist,
        album: r.name,
        coverUrl: r.coverUrl,
        trackCount: r.totalTracks || undefined,
      })
      useRequestStore.getState().upsert(req)
    } catch (err) {
      const quota = err instanceof ApiError && err.status === 429 && typeof err.body?.error === 'string' ? err.body.error : null
      push(quota ?? "Couldn't file your request", 'error')
    } finally {
      setBusy(false)
    }
  }

  if (canDownload) {
    return (
      <Button size="sm" disabled={busy} onClick={() => void download()} aria-label={`Download ${r.name}`}>
        {busy ? 'Starting…' : r.state === 'partial' ? 'Download missing' : 'Download'}
      </Button>
    )
  }
  if (canRequest) {
    if (request?.status === 'pending' || request?.status === 'approved') return <span>Requested</span>
    return (
      <Button size="sm" disabled={busy} onClick={() => void ask()} aria-label={`Request ${r.name}`}>
        Request
      </Button>
    )
  }
  return <span>{r.state === 'partial' ? 'Partly in your library' : 'Not in your library'}</span>
}
