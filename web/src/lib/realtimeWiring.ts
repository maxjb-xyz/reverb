import { useEffect } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { RealtimeConnection, type WebSocketLike } from './realtime'
import { useDownloads } from './downloadStore'
import { useLibraryRevision } from './libraryRevisionStore'
import { getDownloads, getQueueState } from './downloadApi'
import { usePlayer } from './playerStore'
import { getMyRequests, getAllRequests, useRequestStore, type RequestEventPayload } from './requestApi'
import { getNotifications, useNotificationStore, type Notification } from './notificationApi'
import { invalidateFollowing } from './followApi'
import { fetchMe, useAuthStore } from './authStore'
import { useToastStore } from './toastStore'
import { usePendingPlay } from './pendingPlayStore'
import { handlePlaybackFrame, setPlaybackTransport } from './playbackSession'
import type { DownloadEvent, DownloadRemovedEvent, LibraryUpdatedEvent, PlaylistChangedEvent, QueueStateEvent, RealtimeEvent, Track } from './types'
import { applyLikesEvent, onLikesChanged, refreshLikes, resetLikes } from './likesStore'
import type { LikesChangedEvent } from './likesApi'

// trackFromJob synthesizes a minimal library Track for play-when-ready auto-play,
// using the re-matched libraryTrackId. The stream proxy plays by id; the rest is
// best-effort display metadata.
function trackFromJob(libraryTrackId: string, meta: { title?: string; album?: string; artist?: string; durationMs?: number; isrc?: string }): Track {
  return {
    id: libraryTrackId,
    title: meta.title ?? '',
    albumId: '',
    album: meta.album ?? '',
    artistId: '',
    artist: meta.artist ?? '',
    coverArtId: '',
    trackNumber: 0,
    discNumber: 0,
    durationMs: meta.durationMs ?? 0,
    bitRate: 0,
    suffix: '',
    contentType: '',
    isrc: meta.isrc,
  }
}

// useRealtime opens ONE app-wide WebSocket (distinct from the SSE search stream),
// fans typed events into the download store, drives TanStack invalidation, and
// auto-plays a completion whose job was started with playWhenReady. makeSocket is
// injectable for tests (a stub socket; no real network/media).
export function useRealtime(makeSocket?: (url: string) => WebSocketLike): void {
  const qc = useQueryClient()
  // Read the player action imperatively to avoid re-subscribing the effect.
  const playTrackList = usePlayer((s) => s.playTrackList)

  useEffect(() => {
    // Broad library invalidation is the MVP behavior; per-album/artist is a
    // best-effort optimization applied only when the id is present (deferred:
    // the backend may surface empty artistId/albumId on download.complete).
    // Detail-page queries use separate root keys — invalidate them too so a
    // completed download flips a missing row to playable without a hard reload.
    function invalidateLibrary(ids?: { artistId?: string; albumId?: string }) {
      void qc.invalidateQueries({ queryKey: ['library'] })
      if (ids?.albumId) void qc.invalidateQueries({ queryKey: ['library', 'album', ids.albumId] })
      if (ids?.artistId) void qc.invalidateQueries({ queryKey: ['library', 'artist', ids.artistId] })
      void qc.invalidateQueries({ queryKey: ['album-detail'] })
      void qc.invalidateQueries({ queryKey: ['artist-detail'] })
      void qc.invalidateQueries({ queryKey: ['synced-playlist'] })
    }

    function onEvent(frame: RealtimeEvent) {
      if (frame.type.startsWith('playback.')) {
        handlePlaybackFrame(frame.type, frame.payload)
        return
      }
      switch (frame.type) {
        case 'download.queued':
        case 'download.progress':
        case 'download.failed': {
          const event = frame.payload as DownloadEvent
          useDownloads.getState().applyEvent(event)
          if (event.status === 'running') usePendingPlay.getState().update(event.jobId, event.progress)
          if (event.status === 'failed' || event.status === 'canceled') usePendingPlay.getState().fail(event.jobId)
          break
        }
        case 'download.complete': {
          const ev = frame.payload as DownloadEvent
          useDownloads.getState().applyEvent(ev)
          // After applying, read the job to see if it was play-when-ready.
          const job = useDownloads.getState().jobs[ev.jobId]
          const trackId = ev.libraryTrackId || job?.libraryTrackId || ''
          // playWhenReady: auto-play only if nothing is currently playing. If the
          // user is already listening to something else, don't hijack playback —
          // queue the freshly-downloaded track instead and let them know via toast.
          if (job?.playWhenReady && trackId) {
            const track = trackFromJob(trackId, { title: job.title, album: job.album, artist: job.artist, isrc: job.isrc })
            if (usePlayer.getState().current === null) {
              playTrackList([track], 0)
            } else {
              usePlayer.getState().enqueue(track)
              useToastStore.getState().push(`"${job.title}" is ready — added to your queue`, 'success')
            }
          }
          usePendingPlay.getState().clear(ev.jobId)
          invalidateLibrary({ artistId: ev.artistId, albumId: ev.albumId })
          // Bump the library revision so coverage streams re-open and chips flip.
          useLibraryRevision.getState().bump()
          break
        }
        case 'library.updated': {
          const ev = frame.payload as LibraryUpdatedEvent
          const albumId = ev.albumIds?.[0]
          const artistId = ev.artistIds?.[0]
          invalidateLibrary({ artistId, albumId })
          // Bump the library revision so coverage streams re-open and chips flip.
          useLibraryRevision.getState().bump()
          break
        }
        case 'library.indexed': {
          // The server's lists have caught up with the change: fetch those on
          // screen again. The rest already followed library.updated.
          void qc.invalidateQueries({ queryKey: ['library'] })
            break
          }
        case 'likes.changed': {
          applyLikesEvent(frame.payload as LikesChangedEvent)
          break
        }
        case 'download.queue': {
          useDownloads.getState().setPaused((frame.payload as QueueStateEvent).paused)
          break
        }
        case 'download.removed': {
          useDownloads.getState().remove((frame.payload as DownloadRemovedEvent).jobIds)
          break
        }
        case 'playlist.changed': {
          const { playlistId } = frame.payload as PlaylistChangedEvent
          void qc.invalidateQueries({ queryKey: ['synced-playlists'] })
          void qc.invalidateQueries({ queryKey: ['synced-playlist', playlistId] })
          void qc.invalidateQueries({ queryKey: ['playlist-sharing', playlistId] })
          break
        }
        case 'request.created': {
          useRequestStore.getState().applyRequestEvent(frame.payload as RequestEventPayload)
          break
        }
        case 'notification': {
          const { notification } = frame.payload as { notification: Notification }
          useNotificationStore.getState().add(notification)
          if (notification.type === 'new_release') invalidateFollowing(qc)
          break
        }
        case 'request.updated': {
          const payload = frame.payload as RequestEventPayload
          useRequestStore.getState().applyRequestEvent(payload)
          const { status, title } = payload.request
          if (status === 'fulfilled') {
            useToastStore.getState().push(`Your request for "${title}" was added`, 'success')
          } else if (status === 'denied') {
            useToastStore.getState().push(`Your request for "${title}" was denied`, 'error')
          } else if (status === 'failed') {
            useToastStore.getState().push(`Your request for "${title}" failed`, 'error')
          }
          break
        }
        default:
          break
      }
    }

    // Likes lists follow every change, a few at a time when many come at once.
    let likesTimer: ReturnType<typeof setTimeout> | null = null
    const stopLikes = onLikesChanged(() => {
      likesTimer ??= setTimeout(() => {
        likesTimer = null
        void qc.invalidateQueries({ queryKey: ['likes'] })
        // A like clears a thumbs-down.
        void qc.invalidateQueries({ queryKey: ['taste'] })
      }, 300)
    })
    let openedBefore = false

    function onOpen() {
      // Changes made while the connection was down were missed.
      if (openedBefore) {
        refreshLikes()
        for (const key of ['synced-playlists', 'synced-playlist', 'playlist-sharing']) {
          void qc.invalidateQueries({ queryKey: [key] })
        }
      }
      openedBefore = true
      // Join the account's listening session as a device.
      setPlaybackTransport((f) => {
        conn.send(f)
      })
      // Resync the full job list on (re)connect so we never miss a transition.
      void getDownloads().then((jobs) => useDownloads.getState().setAll(jobs))
      // Resync the paused flag (another client may have paused while we were away).
      void getQueueState()
        .then((q) => useDownloads.getState().setPaused(q.paused))
        .catch(() => {})
      // Hydrate the request store for the capabilities the user has, so the
      // pending-count nav badge and track "Requested" affordance are correct on
      // load — not only after visiting /requests.
      const auth = useAuthStore.getState()
      if (auth.can('request')) {
        void getMyRequests()
          .then((r) => useRequestStore.getState().setMine(r))
          .catch(() => {})
      }
      if (auth.can('manage_requests')) {
        void getAllRequests('pending')
          .then((r) => useRequestStore.getState().setQueue(r))
          .catch(() => {})
      }
      // Hydrate notifications for all authed users — no cap gate.
      void getNotifications()
        .then((r) => useNotificationStore.getState().setAll(r.notifications, r.unread))
        .catch(() => {})
    }

    function onClose() {
      setPlaybackTransport(null)
    }

    // Signed out from elsewhere: a reset password, a disabled account, another
    // device. Reloading lands on the login page. Ask first, because another tab
    // may have signed in again since.
    function onSessionEnded() {
      void fetchMe()
        .then((me) => {
          if (me === null) window.location.reload()
        })
        .catch(() => {})
    }

    const conn = new RealtimeConnection({ onEvent, onOpen, onClose, onSessionEnded }, makeSocket)
    return () => {
      stopLikes()
      if (likesTimer) clearTimeout(likesTimer)
      resetLikes() // the shell goes away on sign-out
      setPlaybackTransport(null)
      conn.close()
    }
    // playTrackList is stable (zustand action); makeSocket is test-only/stable.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [qc])

  // Polling fallback: while any download is active, refresh the job list on an
  // interval. The WebSocket is the primary channel, but a reverse proxy that
  // doesn't upgrade WebSocket connections would otherwise leave the UI frozen at
  // the optimistic "queued" state — this keeps it accurate regardless.
  const activeCount = useDownloads((s) => s.active().length)
  useEffect(() => {
    if (activeCount === 0) return
    const t = setInterval(() => {
      void getDownloads().then((jobs) => useDownloads.getState().setAll(jobs))
    }, 3000)
    return () => clearInterval(t)
  }, [activeCount])
}
