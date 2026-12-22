import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { PlaybackSection } from './PlaybackSection'
import { usePlayer } from '../../lib/playerStore'
import { loadPlaybackPrefs } from '../../lib/playbackPrefs'

beforeEach(() => {
  localStorage.clear()
  usePlayer.getState().setCrossfade(0)
  usePlayer.getState().setStreamQuality('original')
})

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
    expect(loadPlaybackPrefs()).toEqual({ crossfadeMs: 0, streamQuality: 'normal' })
    expect(screen.getByRole('tab', { name: 'Normal' })).toHaveAttribute('aria-selected', 'true')
  })
})
