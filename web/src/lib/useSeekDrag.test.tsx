import { fireEvent, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { useSeekDrag } from './useSeekDrag'

function Bar({ seek }: { seek(ms: number): void }) {
  const { previewMs, handlers } = useSeekDrag(200_000, seek)
  return <div data-testid="bar" {...handlers}>{previewMs ?? 'idle'}</div>
}

it('previews while dragging and seeks once on release', () => {
  const seek = vi.fn()
  render(<Bar seek={seek} />)
  const bar = screen.getByTestId('bar')
  bar.getBoundingClientRect = () => ({ left: 0, width: 200, top: 0, height: 9, right: 200, bottom: 9, x: 0, y: 0, toJSON: () => ({}) })
  fireEvent.pointerDown(bar, { button: 0, clientX: 20 })
  fireEvent.pointerMove(bar, { clientX: 100 })
  expect(bar).toHaveTextContent('100000')
  expect(seek).not.toHaveBeenCalled()
  fireEvent.pointerUp(bar, { clientX: 150 })
  fireEvent.click(bar, { clientX: 150 })
  expect(seek.mock.calls).toEqual([[150_000]])
  expect(bar).toHaveTextContent('idle')
  fireEvent.click(bar, { clientX: 50 })
  expect(seek).toHaveBeenLastCalledWith(50_000)
})
