import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from './api'
import { flushOutbox, isUnreachable, keepForLater, startOutbox } from './outbox'
import { recordListen, type ListenInput } from './tasteApi'

const post = vi.hoisted(() => vi.fn())
vi.mock('./api', async (orig) => ({ ...(await orig<typeof import('./api')>()), api: { post } }))
const kept = () => JSON.parse(localStorage.getItem('reverb.outbox.v1') ?? '[]') as unknown[]

let stop = () => {}
beforeEach(async () => {
  localStorage.clear()
  post.mockReset().mockResolvedValue(null)
  stop = startOutbox('u1')
  await flushOutbox()
})
afterEach(() => stop())

describe('outbox', () => {
  it('keeps what could not be sent and sends it in order later', async () => {
    post.mockRejectedValue(new TypeError('Failed to fetch'))
    await recordListen({ title: 'a' } as ListenInput)
    keepForLater('/plays', { n: 2 })
    await flushOutbox()
    expect(kept()).toHaveLength(2)
    post.mockReset().mockResolvedValue(null)
    await flushOutbox()
    expect(post.mock.calls).toEqual([['/listens', { title: 'a' }], ['/plays', { n: 2 }]])
    expect(kept()).toHaveLength(0)
  })

  it('drops an entry the server refuses, but not while signed out', async () => {
    keepForLater('/plays', {})
    post.mockRejectedValueOnce(new ApiError('POST', '/plays', 401))
    await flushOutbox()
    expect(kept()).toHaveLength(1)
    post.mockRejectedValueOnce(new ApiError('POST', '/plays', 400))
    await flushOutbox()
    expect(kept()).toHaveLength(0)
  })

  it("leaves other users' entries alone", async () => {
    keepForLater('/plays', { of: 'u1' })
    stop()
    stop = startOutbox('u2')
    await flushOutbox()
    expect(post).not.toHaveBeenCalled()
    expect(kept()).toHaveLength(1)
  })

  it('tells an unreachable server from a refusal', () => {
    expect(isUnreachable(new TypeError('x'))).toBe(true)
    expect(isUnreachable(new ApiError('GET', '/', 502))).toBe(true)
    expect(isUnreachable(new ApiError('GET', '/', 500))).toBe(false)
  })
})
