import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import { usePlayer } from '../../lib/playerStore'
import { testTrack as track } from '../../lib/testTrack'
import { QueueList } from './QueueList'

const queue = () => usePlayer.getState().queue.map((t) => t.id)
beforeEach(() => act(() => {
  usePlayer.getState().playTrackList([track('1'), track('2'), track('3')], 0)
  usePlayer.getState().addToQueue([track('9')])
}))

describe('QueueList', () => {
  it('separates what the listener queued from the rest, and clears only that', () => {
    render(<QueueList />)
    const text = screen.getByTestId('queue-list').textContent!
    const order = ['Now playing', 'Song 1', 'Next in queue', 'Song 9', 'Next up', 'Song 2', 'Song 3'].map((t) => text.indexOf(t))
    expect(order).toEqual([...order].sort((a, b) => a - b))
    expect(order).not.toContain(-1)
    fireEvent.click(screen.getByRole('button', { name: 'Clear queue' }))
    expect(queue()).toEqual(['1', '2', '3'])
    expect(screen.queryByText('Next in queue')).toBeNull()
  })

  it('removes, jumps and moves with the keyboard, never above the current song', () => {
    render(<QueueList />)
    fireEvent.keyDown(screen.getByRole('button', { name: /^Move Song 2/ }), { key: 'ArrowDown' })
    expect(queue()).toEqual(['1', '9', '3', '2'])
    fireEvent.keyDown(screen.getByRole('button', { name: /^Move Song 9/ }), { key: 'ArrowUp' })
    expect(queue()).toEqual(['1', '9', '3', '2'])
    fireEvent.click(screen.getByRole('button', { name: 'Remove Song 3 from the queue' }))
    expect(queue()).toEqual(['1', '9', '2'])
    fireEvent.click(screen.getByRole('button', { name: 'Play Song 2' }))
    expect(usePlayer.getState().current?.id).toBe('2')
  })

  it('drags a row to where it is dropped', () => {
    render(<QueueList />)
    screen.getAllByTestId('queue-row').forEach((el, i) => {
      el.getBoundingClientRect = () => ({ top: i * 50, height: 50, bottom: i * 50 + 50, left: 0, right: 0, width: 0, x: 0, y: 0, toJSON: () => ({}) })
    })
    const grip = screen.getByRole('button', { name: /^Move Song 9/ })
    fireEvent.pointerDown(grip, { button: 0, clientY: 25 })
    fireEvent.pointerMove(grip, { clientY: 130 })
    fireEvent.pointerUp(grip)
    expect(queue()).toEqual(['1', '2', '3', '9'])
  })
})
