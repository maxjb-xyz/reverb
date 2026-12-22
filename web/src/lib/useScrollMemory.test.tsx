import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, fireEvent, render } from '@testing-library/react'
import { useRef } from 'react'
import { useScrollMemory } from './useScrollMemory'

function Page({ at, back = false }: { at: string; back?: boolean }) {
  const ref = useRef<HTMLDivElement>(null)
  useScrollMemory(ref, at, back)
  return <div ref={ref} data-testid="main" />
}

// jsdom has no layout: let the test say how far the element can scroll.
let room = 5000
beforeEach(() => {
  vi.useFakeTimers()
  room = 5000
  let top = 0
  vi.spyOn(Element.prototype, 'scrollTop', 'get').mockImplementation(() => top)
  vi.spyOn(Element.prototype, 'scrollTop', 'set').mockImplementation((v) => { top = Math.min(v, room) })
})
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

it('returns to where the page was, waiting for it to grow', () => {
  const { getByTestId, rerender } = render(<Page at="a" />)
  const main = getByTestId('main')
  main.scrollTop = 1200
  fireEvent.scroll(main)
  rerender(<Page at="b" />)
  main.scrollTop = 0
  fireEvent.scroll(main)

  room = 300 // the page has only its first rows
  rerender(<Page at="a" back />)
  expect(main.scrollTop).toBe(300)
  fireEvent.scroll(main) // must not replace what was saved
  room = 5000
  act(() => void vi.advanceTimersByTime(50))
  expect(main.scrollTop).toBe(1200)

  // Once there it lets go.
  main.scrollTop = 40
  act(() => void vi.advanceTimersByTime(50))
  expect(main.scrollTop).toBe(40)
})

it('leaves a new page alone, and gives way to the user', () => {
  const { getByTestId, rerender } = render(<Page at="c" />)
  const main = getByTestId('main')
  main.scrollTop = 1200
  fireEvent.scroll(main)
  rerender(<Page at="d" />)
  main.scrollTop = 0
  rerender(<Page at="c" />)
  expect(main.scrollTop).toBe(0)

  rerender(<Page at="d" />)
  room = 300
  rerender(<Page at="c" back />)
  fireEvent.wheel(main)
  room = 5000
  act(() => void vi.advanceTimersByTime(100))
  expect(main.scrollTop).toBe(300)
})
