import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { PlaybackSection } from './PlaybackSection'
import { usePlayer } from '../../lib/playerStore'
import { loadPlaybackPrefs } from '../../lib/playbackPrefs'

beforeEach(() => {
  localStorage.clear()
  usePlayer.getState().setCrossfade(0)
  usePlayer.getState().setStreamQuality('original')
  usePlayer.getState().setNormalization('track')
  usePlayer.getState().setEqualizer({ enabled: false, gains: Array(10).fill(0) })
})

afterEach(() => vi.unstubAllGlobals())

describe('PlaybackSection', () => {
  it('shows crossfade off by default', () => {
    render(<PlaybackSection />)
    expect(screen.getByRole('tab', { name: 'Off' })).toHaveAttribute('aria-selected', 'true')
  })

  it('sets the crossfade on the player and remembers it on this device', () => {
    render(<PlaybackSection />)
    fireEvent.click(screen.getByRole('tab', { name: '6 s' }))
    expect(usePlayer.getState().crossfadeMs).toBe(6000)
    expect(loadPlaybackPrefs().crossfadeMs).toBe(6000)
    expect(screen.getByRole('tab', { name: '6 s' })).toHaveAttribute('aria-selected', 'true')
  })

  it('sets the streaming quality and remembers it on this device', () => {
    render(<PlaybackSection />)
    expect(screen.getByRole('tab', { name: 'Original' })).toHaveAttribute('aria-selected', 'true')
    fireEvent.click(screen.getByRole('tab', { name: 'Normal' }))
    expect(usePlayer.getState().streamQuality).toBe('normal')
    expect(loadPlaybackPrefs()).toMatchObject({ crossfadeMs: 0, streamQuality: 'normal' })
    expect(screen.getByRole('tab', { name: 'Normal' })).toHaveAttribute('aria-selected', 'true')
  })
})

describe('volume normalization', () => {
  it('defaults to track and remembers a change', () => {
    render(<PlaybackSection />)
    const select = screen.getByRole('combobox', { name: 'Volume normalization' })
    expect(select).toHaveValue('track')
    fireEvent.change(select, { target: { value: 'album' } })
    expect(select).toHaveValue('album')
    expect(loadPlaybackPrefs().normalization).toBe('album')
  })
})

describe('equalizer', () => {
  it('is off by default, warns about iPhones, and says when it cannot work', () => {
    const { unmount } = render(<PlaybackSection />)
    expect(screen.getByText('This browser cannot run an equalizer.')).toBeInTheDocument() // jsdom has no Web Audio
    unmount()
    vi.stubGlobal('AudioContext', class {})
    render(<PlaybackSection />)
    expect(screen.getByRole('switch', { name: 'Equalizer' })).toHaveAttribute('aria-checked', 'false')
    expect(screen.getByText(/On an iPhone it can stop the music/)).toBeInTheDocument()
    expect(screen.queryByRole('slider')).toBeNull()
  })

  it('applies a preset, a single band and a reset', () => {
    vi.stubGlobal('AudioContext', class {})
    render(<PlaybackSection />)
    fireEvent.click(screen.getByRole('switch', { name: 'Equalizer' }))
    const preset = screen.getByRole('combobox', { name: 'Equalizer preset' })
    expect(preset).toHaveValue('flat')
    fireEvent.change(preset, { target: { value: 'bass' } })
    expect(loadPlaybackPrefs().equalizer).toMatchObject({ enabled: true, gains: [6, 5, 4, 2, 0, 0, 0, 0, 0, 0] })
    fireEvent.change(screen.getByRole('slider', { name: '1 kHz' }), { target: { value: '-4' } })
    expect(loadPlaybackPrefs().equalizer.gains[5]).toBe(-4)
    expect(preset).toHaveValue('custom')
    expect(screen.getByRole('slider', { name: '1 kHz' })).toHaveAttribute('aria-valuetext', '-4 dB')
    fireEvent.click(screen.getByRole('button', { name: 'Reset' }))
    expect(preset).toHaveValue('flat')
    expect(loadPlaybackPrefs().equalizer).toMatchObject({ enabled: true, gains: Array(10).fill(0) })
  })
})
