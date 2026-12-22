import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { useSession } from '../lib/playbackSession'
import { cancelSleepTimer, useSleepTimer } from '../lib/sleepTimer'
import { SleepTimerButton } from './SleepTimerButton'

afterEach(() => {
  act(() => {
    cancelSleepTimer()
    useSession.setState({ connected: false, devices: [], activeDeviceId: '' })
  })
  vi.useRealTimers()
})

describe('SleepTimerButton', () => {
  it('starts a timer, shows the time left, and turns it off', () => {
    vi.useFakeTimers()
    render(<SleepTimerButton />)
    fireEvent.click(screen.getByRole('button', { name: 'Sleep timer' }))
    fireEvent.click(screen.getByRole('menuitem', { name: '15 minutes' }))
    act(() => void vi.advanceTimersByTime(5000))
    const button = screen.getByRole('button', { name: 'Sleep timer: 14:55' })
    expect(button).toHaveTextContent('14:55')
    fireEvent.click(button)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Turn off timer' }))
    expect(useSleepTimer.getState().mode).toBe('off')
    expect(screen.getByRole('button')).toHaveTextContent('')
  })

  it('offers the end of the song', () => {
    render(<SleepTimerButton size="md" />)
    fireEvent.click(screen.getByRole('button'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'End of this song' }))
    expect(screen.getByRole('button', { name: 'Sleep timer: End of song' })).toBeInTheDocument()
  })

  it('explains itself while another device plays, without the end of song choice', () => {
    act(() => useSession.setState({ connected: true, activeDeviceId: 'p', devices: [{ id: 'p', name: 'Pixel', kind: 'phone' }] }))
    render(<SleepTimerButton />)
    fireEvent.click(screen.getByRole('button'))
    expect(screen.queryByText('End of this song')).toBeNull()
    expect(screen.getByText(/It tells Pixel to stop/)).toBeInTheDocument()
  })
})
