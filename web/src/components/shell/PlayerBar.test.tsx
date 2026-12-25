import { describe, expect, it, beforeEach, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, act } from '@testing-library/react'
import { PlayerBar } from './PlayerBar'
import { usePlayer, engine } from '../../lib/playerStore'
import { useUI } from '../../lib/uiStore'
import type { Track } from '../../lib/types'
import { useAlbumPalette } from '../../lib/useAlbumPalette'
import { useLyrics } from '../../lib/lyricsApi'
vi.mock('../../lib/useAlbumPalette', () => ({ useAlbumPalette: vi.fn(() => null) }))
vi.mock('../../lib/peaksApi', () => ({ usePeaks: vi.fn(() => ({ data: null })) }))
vi.mock('../../lib/lyricsApi', () => ({ useLyrics: vi.fn(() => ({ data: null })) }))

const mockNavigate = vi.fn()
vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>()
  return { ...actual, useNavigate: () => mockNavigate }
})

function track(id: string): Track {
  return {
    id,
    title: 'Song ' + id,
    albumId: 'al',
    album: 'Album',
    artistId: 'ar',
    artist: 'Artist',
    coverArtId: 'co',
    trackNumber: 1,
    discNumber: 1,
    durationMs: 200000,
    bitRate: 320,
    suffix: 'mp3',
    contentType: 'audio/mpeg',
  }
}

describe('PlayerBar (shell)', () => {
  beforeEach(() => {
    act(() => {
      usePlayer.getState().playTrackList([track('1'), track('2')], 0)
      useUI.getState().closePanel()
    })
  })

  it('shows the current track title and artist', () => {
    render(<PlayerBar />)
    expect(screen.getByText('Song 1')).toBeInTheDocument()
    expect(screen.getAllByText('Artist').length).toBeGreaterThan(0)
  })

  it('clicking the artist name navigates to the source-qualified artist route', () => {
    mockNavigate.mockClear()
    render(<PlayerBar />)
    fireEvent.click(screen.getByRole('button', { name: 'Artist' }))
    expect(mockNavigate).toHaveBeenCalledWith('/artist/library/ar')
  })

  it('artist button navigates to /artist/spotify/:id when artistExternalId is set', () => {
    const trackWithExtId: Track = { ...track('1'), artistExternalId: 'ext-99' }
    act(() => {
      usePlayer.getState().playTrackList([trackWithExtId], 0)
    })
    mockNavigate.mockClear()
    render(<PlayerBar />)
    fireEvent.click(screen.getByRole('button', { name: 'Artist' }))
    expect(mockNavigate).toHaveBeenCalledWith('/artist/spotify/ext-99')
  })

  it('artist button navigates to /artist/library/:id when no artistExternalId', () => {
    act(() => {
      usePlayer.getState().playTrackList([track('1')], 0)
    })
    mockNavigate.mockClear()
    render(<PlayerBar />)
    fireEvent.click(screen.getByRole('button', { name: 'Artist' }))
    expect(mockNavigate).toHaveBeenCalledWith('/artist/library/ar')
  })

  // --- transport button actions ---

  it('play/pause button click calls toggle on the engine', () => {
    const spy = vi.spyOn(engine, 'toggle')
    render(<PlayerBar />)
    // Match exactly "Play" or "Pause", not "Mini player"
    fireEvent.click(screen.getByRole('button', { name: /^(Play|Pause)$/i }))
    expect(spy).toHaveBeenCalledTimes(1)
    spy.mockRestore()
  })

  it('Previous button click calls prev on the engine', () => {
    const spy = vi.spyOn(engine, 'prev')
    render(<PlayerBar />)
    fireEvent.click(screen.getByRole('button', { name: /previous/i }))
    expect(spy).toHaveBeenCalledTimes(1)
    spy.mockRestore()
  })

  it('Next button click calls next on the engine', () => {
    const spy = vi.spyOn(engine, 'next')
    render(<PlayerBar />)
    fireEvent.click(screen.getByRole('button', { name: /next/i }))
    expect(spy).toHaveBeenCalledTimes(1)
    spy.mockRestore()
  })

  it('Shuffle button click calls toggleShuffle on the engine', () => {
    const spy = vi.spyOn(engine, 'toggleShuffle')
    render(<PlayerBar />)
    fireEvent.click(screen.getByRole('button', { name: /shuffle/i }))
    expect(spy).toHaveBeenCalledTimes(1)
    spy.mockRestore()
  })

  it('Repeat button click calls cycleRepeat on the engine', () => {
    const spy = vi.spyOn(engine, 'cycleRepeat')
    render(<PlayerBar />)
    fireEvent.click(screen.getByRole('button', { name: /repeat/i }))
    expect(spy).toHaveBeenCalledTimes(1)
    spy.mockRestore()
  })

  // --- add-to-playlist control ---

  it('shows the heart and the song menu when a track is current', () => {
    render(<PlayerBar />)
    expect(screen.getByRole('button', { name: 'Add to Liked Songs' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'More options' })).toBeInTheDocument()
  })

  it('hides the heart and the song menu when nothing is playing', () => {
    act(() => {
      usePlayer.getState().playTrackList([], 0)
    })
    render(<PlayerBar />)
    expect(screen.queryByRole('button', { name: 'Add to Liked Songs' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'More options' })).not.toBeInTheDocument()
  })

  // --- right-panel toggling ---

  it('Queue button toggles the queue, and the cover the now-playing panel', () => {
    render(<PlayerBar />)
    fireEvent.click(screen.getByRole('button', { name: /queue/i }))
    expect(useUI.getState().rightPanel).toBe('queue')
    fireEvent.click(screen.getByRole('button', { name: /queue/i }))
    expect(useUI.getState().rightPanel).toBe(null)
    fireEvent.click(screen.getByRole('button', { name: 'Now playing view' }))
    expect(useUI.getState().rightPanel).toBe('nowplaying')
  })

  it('Q opens the queue with a button focused, but not while typing', () => {
    render(<><PlayerBar /><input aria-label="box" /></>)
    fireEvent.keyDown(screen.getByRole('textbox', { name: 'box' }), { key: 'q' })
    expect(useUI.getState().rightPanel).toBe(null)
    fireEvent.keyDown(document.body, { key: 'q', ctrlKey: true })
    expect(useUI.getState().rightPanel).toBe(null)
    fireEvent.keyDown(screen.getByRole('button', { name: 'Next' }), { key: 'q' })
    expect(useUI.getState().rightPanel).toBe('queue')
    act(() => useUI.getState().closePanel())
  })

  it('toggles the cinema view from the expand button', () => {
    render(<PlayerBar />)
    fireEvent.click(screen.getByLabelText('Full screen'))
    expect(useUI.getState().cinemaOpen).toBe(true)
  })

  // --- lyrics button ---

  it('shows a "Lyrics" button when lyrics are available and clicking it toggles lyricsOpen', () => {
    vi.mocked(useLyrics).mockReturnValue({ data: { synced: false, plain: 'la la la' } } as ReturnType<typeof useLyrics>)
    render(<PlayerBar />)
    const button = screen.getByRole('button', { name: 'Lyrics' })
    fireEvent.click(button)
    expect(useUI.getState().lyricsOpen).toBe(true)
  })

  it('hides the "Lyrics" button when useLyrics returns null', () => {
    vi.mocked(useLyrics).mockReturnValue({ data: null } as ReturnType<typeof useLyrics>)
    render(<PlayerBar />)
    expect(screen.queryByRole('button', { name: 'Lyrics' })).not.toBeInTheDocument()
  })

  it('volume button mutes and restores the previous volume', () => {
    act(() => usePlayer.getState().setVolume(0.42))
    render(<PlayerBar />)

    fireEvent.click(screen.getByRole('button', { name: 'Mute' }))
    expect(usePlayer.getState().volume).toBe(0)

    fireEvent.click(screen.getByRole('button', { name: 'Unmute' }))
    expect(usePlayer.getState().volume).toBe(0.42)
  })

  // --- seek bar ---

  it('seek bar click calls seekMs with ratio * durationMs', () => {
    const eng = engine as unknown as { durationMs: number; emit(): void }
    act(() => {
      eng.durationMs = 200000
      eng.emit()
    })

    const seekSpy = vi.spyOn(engine, 'seekMs')
    render(<PlayerBar />)

    const seekBar = screen.getByRole('slider', { name: /seek/i })

    vi.spyOn(seekBar, 'getBoundingClientRect').mockReturnValue({
      left: 100,
      width: 400,
      top: 0,
      bottom: 0,
      right: 500,
      height: 0,
      x: 100,
      y: 0,
      toJSON: () => ({}),
    } as DOMRect)

    act(() => {
      fireEvent.click(seekBar, { clientX: 300 })
    })

    expect(seekSpy).toHaveBeenCalledTimes(1)
    expect(seekSpy).toHaveBeenCalledWith(100000) // 0.5 * 200000
    seekSpy.mockRestore()

    act(() => {
      eng.durationMs = 0
      eng.emit()
    })
  })

  it('seek bar is keyboard focusable (tabIndex=0) and operable via arrows/Home/End', () => {
    const eng = engine as unknown as { durationMs: number; emit(): void }
    act(() => {
      eng.durationMs = 200000
      eng.emit()
    })

    const seekSpy = vi.spyOn(engine, 'seekMs')
    render(<PlayerBar />)

    const seekBar = screen.getByRole('slider', { name: /seek/i })
    expect(seekBar).toHaveAttribute('tabindex', '0')

    // currentTimeMs defaults to 0 in tests
    act(() => { fireEvent.keyDown(seekBar, { key: 'ArrowRight' }) })
    expect(seekSpy).toHaveBeenLastCalledWith(5000)

    act(() => { fireEvent.keyDown(seekBar, { key: 'ArrowLeft' }) })
    expect(seekSpy).toHaveBeenLastCalledWith(0)

    act(() => { fireEvent.keyDown(seekBar, { key: 'End' }) })
    expect(seekSpy).toHaveBeenLastCalledWith(200000)

    act(() => { fireEvent.keyDown(seekBar, { key: 'Home' }) })
    expect(seekSpy).toHaveBeenLastCalledWith(0)

    seekSpy.mockRestore()
    act(() => {
      eng.durationMs = 0
      eng.emit()
    })
  })

  // --- keyboard shortcuts ---

  describe('keyboard shortcuts', () => {
    afterEach(() => {
      vi.restoreAllMocks()
    })

    it('Space key calls toggle and prevents default', () => {
      const toggleSpy = vi.spyOn(engine, 'toggle')
      render(<PlayerBar />)

      const event = new KeyboardEvent('keydown', { code: 'Space', bubbles: true, cancelable: true })
      const preventDefaultSpy = vi.spyOn(event, 'preventDefault')

      act(() => {
        window.dispatchEvent(event)
      })

      expect(toggleSpy).toHaveBeenCalledTimes(1)
      expect(preventDefaultSpy).toHaveBeenCalledTimes(1)
    })

    it('Space key does NOT call toggle when an <input> is focused', () => {
      const toggleSpy = vi.spyOn(engine, 'toggle')
      render(
        <>
          <PlayerBar />
          <input data-testid="text-input" />
        </>,
      )

      const input = screen.getByTestId('text-input')
      input.focus()

      act(() => {
        input.dispatchEvent(new KeyboardEvent('keydown', { code: 'Space', bubbles: true, cancelable: true }))
      })

      expect(toggleSpy).not.toHaveBeenCalled()
    })

    it('ArrowRight seeks forward 5 seconds', () => {
      const seekSpy = vi.spyOn(engine, 'seekMs')
      render(<PlayerBar />)

      act(() => {
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }))
      })

      expect(seekSpy).toHaveBeenCalledTimes(1)
      expect(seekSpy).toHaveBeenCalledWith(5000)
    })

    it('Shift+ArrowRight calls next and does NOT call seekMs', () => {
      const nextSpy = vi.spyOn(engine, 'next')
      const seekSpy = vi.spyOn(engine, 'seekMs')
      render(<PlayerBar />)

      act(() => {
        window.dispatchEvent(
          new KeyboardEvent('keydown', { key: 'ArrowRight', shiftKey: true, bubbles: true, cancelable: true }),
        )
      })

      expect(nextSpy).toHaveBeenCalledTimes(1)
      expect(seekSpy).not.toHaveBeenCalled()
    })

    it('Shift+ArrowLeft calls prev and does NOT call seekMs', () => {
      const prevSpy = vi.spyOn(engine, 'prev')
      const seekSpy = vi.spyOn(engine, 'seekMs')
      render(<PlayerBar />)

      act(() => {
        window.dispatchEvent(
          new KeyboardEvent('keydown', { key: 'ArrowLeft', shiftKey: true, bubbles: true, cancelable: true }),
        )
      })

      expect(prevSpy).toHaveBeenCalledTimes(1)
      expect(seekSpy).not.toHaveBeenCalled()
    })
  })

  // --- dynamic tint ---

  describe('dynamic tint', () => {
    beforeEach(() => {
      act(() => {
        usePlayer.getState().playTrackList([track('1')], 0)
        useUI.getState().closePanel()
      })
      vi.mocked(useAlbumPalette).mockReset()
    })

    it('stays dark and only washes the album colour in as a gradient', () => {
      vi.mocked(useAlbumPalette).mockReturnValue({ rgb: [200, 30, 40], text: '#FFFFFF', scrim: false })
      render(<PlayerBar />)
      const bar = screen.getByTestId('player-bar')
      expect(bar.className).toContain('bg-surface')
      expect(bar.style.backgroundColor).toBe('')
      expect(bar.style.backgroundImage).toContain('rgba(200, 30, 40, 0.3)')
    })

    it('has no tint when there is no palette', () => {
      vi.mocked(useAlbumPalette).mockReturnValue(null)
      render(<PlayerBar />)
      expect(screen.getByTestId('player-bar').style.backgroundImage).toBe('')
    })

    it('title keeps the standard text colour whatever the artwork', () => {
      vi.mocked(useAlbumPalette).mockReturnValue({ rgb: [240, 240, 240], text: '#1a1a1a', scrim: false })
      render(<PlayerBar />)
      expect(screen.getByText('Song 1').className).toContain('text-text-primary')
    })
  })

  describe('nothing playing', () => {
    it('dims and disables the transport so it does not look ready to play', () => {
      act(() => usePlayer.setState({ current: null, queue: [], playing: false }))
      vi.mocked(useAlbumPalette).mockReturnValue(null)
      render(<PlayerBar />)
      for (const name of ['Play', 'Previous', 'Next', 'Shuffle']) {
        expect(screen.getByRole('button', { name })).toBeDisabled()
      }
    })
  })
})
