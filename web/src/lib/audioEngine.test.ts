import { afterEach, describe, expect, it, beforeEach, vi } from 'vitest'
import { AudioEngine, type AudioElement } from './audioEngine'
import type { Mixer } from './audioMixer'
import type { Track } from './types'

function track(id: string): Track {
  return {
    id,
    title: 'T' + id,
    albumId: 'al',
    album: 'Album',
    artistId: 'ar',
    artist: 'Artist',
    coverArtId: 'co',
    trackNumber: 1,
    discNumber: 1,
    durationMs: 1000,
    bitRate: 320,
    suffix: 'mp3',
    contentType: 'audio/mpeg',
  }
}

// fakeAudio is a minimal AudioElement stub: records play/pause, fires ended on demand.
class FakeAudio implements AudioElement {
  src = ''
  currentTime = 0
  duration = 0
  volume = 1
  paused = true
  readyState: number | undefined = undefined
  error: { code: number } | null = null
  loads = 0
  private listeners: Record<string, Array<() => void>> = {}
  buffered = { length: 0, end: () => 0, start: () => 0 }
  async play() {
    this.paused = false
  }
  pause() {
    this.paused = true
  }
  load() {
    this.loads++
  }
  addEventListener(type: string, cb: () => void) {
    ;(this.listeners[type] ||= []).push(cb)
  }
  removeEventListener(type: string, cb: () => void) {
    this.listeners[type] = (this.listeners[type] || []).filter((f) => f !== cb)
  }
  fire(type: string) {
    ;(this.listeners[type] || []).forEach((cb) => cb())
  }
}

// FakeMixer records what the engine asks of the Web Audio graph.
class FakeMixer implements Mixer {
  connected = new Set<AudioElement>()
  buses = new Map<AudioElement, string>()
  gains = new Map<AudioElement, number>()
  fades: Array<{ el: AudioElement; from: number; to: number; ms: number }> = []
  ducks: Array<{ level: number; ms: number }> = []
  resumed = 0
  connect(el: AudioElement, bus: 'music' | 'voice' = 'music') {
    this.connected.add(el)
    this.buses.set(el, bus)
    return true
  }
  setGain(el: AudioElement, v: number) {
    this.gains.set(el, v)
  }
  fade(el: AudioElement, from: number, to: number, ms: number) {
    this.fades.push({ el, from, to, ms })
    this.gains.set(el, to)
  }
  duckMusic(level: number, ms: number) {
    this.ducks.push({ level, ms })
  }
  resume() {
    this.resumed++
  }
}

function newEngine(mixer: Mixer | null = null) {
  const audios: FakeAudio[] = []
  const engine = new AudioEngine(
    () => {
      const a = new FakeAudio()
      audios.push(a)
      return a
    },
    (t) => `mock://${t.id}`,
    () => mixer,
  )
  return { engine, audios }
}

const list = [track('1'), track('2'), track('3')]

describe('AudioEngine queue + transport', () => {
  let engine: AudioEngine
  let audios: FakeAudio[]
  beforeEach(() => {
    ;({ engine, audios } = newEngine())
  })

  it('plays a track list from an index', () => {
    engine.playTrackList(list, 1)
    const s = engine.getState()
    expect(s.index).toBe(1)
    expect(s.current?.id).toBe('2')
    expect(s.playing).toBe(true)
  })

  it('next advances and wraps only with repeat all', () => {
    engine.playTrackList(list, 2)
    engine.next() // at last track, repeat off → NO-OP (playing stays true, index unchanged)
    expect(engine.getState().playing).toBe(true)
    expect(engine.getState().index).toBe(2)

    engine.cycleRepeat() // off -> all
    engine.playTrackList(list, 2)
    engine.next()
    expect(engine.getState().index).toBe(0) // wrapped
  })

  it('prev goes back, clamps at start', () => {
    engine.playTrackList(list, 1)
    engine.prev()
    expect(engine.getState().index).toBe(0)
    engine.prev()
    expect(engine.getState().index).toBe(0)
  })

  it('prev restarts current track when >3s in', () => {
    engine.playTrackList(list, 1)
    audios[0].currentTime = 5 // active element; >3s in
    audios[0].fire('timeupdate')
    expect(engine.getState().currentTimeMs).toBeGreaterThan(3000)
    engine.prev()
    const s = engine.getState()
    expect(s.index).toBe(1) // unchanged
    expect(s.currentTimeMs).toBe(0) // restarted
  })

  it('repeat one replays same index on track end', () => {
    engine.playTrackList(list, 0)
    engine.cycleRepeat() // off -> all
    engine.cycleRepeat() // all -> one
    expect(engine.getState().repeat).toBe('one')
    audios[0].fire('ended')
    expect(engine.getState().index).toBe(0)
    expect(engine.getState().playing).toBe(true)
  })

  it('ended advances to next track when repeat off', () => {
    engine.playTrackList(list, 0)
    audios[0].fire('ended')
    expect(engine.getState().index).toBe(1)
  })

  it('shuffle produces a permutation covering all tracks', () => {
    engine.playTrackList(list, 0)
    engine.toggleShuffle()
    const seen = new Set<string>()
    seen.add(engine.getState().current!.id)
    engine.next()
    seen.add(engine.getState().current!.id)
    engine.next()
    seen.add(engine.getState().current!.id)
    expect(seen.size).toBe(3) // all three visited, no repeats within a cycle
  })

  it('enqueue and removeAt mutate the queue', () => {
    engine.setQueue(list, 0)
    engine.enqueue(track('4'))
    expect(engine.getState().queue.length).toBe(4)
    engine.removeAt(3)
    expect(engine.getState().queue.length).toBe(3)
  })

  it('moveItem reorders and keeps current track index correct', () => {
    engine.playTrackList(list, 0) // current = '1'
    engine.moveItem(0, 2) // move current to the end
    const s = engine.getState()
    expect(s.current?.id).toBe('1')
    expect(s.index).toBe(2)
    expect(s.queue.map((t) => t.id)).toEqual(['2', '3', '1'])
  })

  it('playAt jumps to the given index and plays', () => {
    engine.playTrackList(list, 0)
    engine.playAt(2)
    const s = engine.getState()
    expect(s.index).toBe(2)
    expect(s.current?.id).toBe('3')
    expect(s.playing).toBe(true)
  })

  it('playAt is a no-op for out-of-range indices', () => {
    engine.playTrackList(list, 0)
    engine.playAt(99)
    expect(engine.getState().index).toBe(0) // unchanged
    engine.playAt(-1)
    expect(engine.getState().index).toBe(0) // unchanged
  })

  it('the queue shows the shuffled order, so jumping to an entry plays what it says', () => {
    engine.playTrackList(list, 0)
    engine.toggleShuffle()
    const shown = engine.getState().queue[2]
    engine.playAt(2)
    expect(engine.getState().current?.id).toBe(shown.id)
  })

  it('playing a list with shuffle on starts with the chosen song', () => {
    engine.toggleShuffle()
    engine.playTrackList(list, 2)
    const s = engine.getState()
    expect(s.current?.id).toBe('3')
    expect(s.index).toBe(0)
    expect(s.queue.map((t) => t.id).sort()).toEqual(['1', '2', '3'])
  })

  it('queued songs play next and leave the current song alone', () => {
    engine.playTrackList(list, 0)
    const loads = audios[0].loads
    engine.addToQueue([track('x')])
    engine.playNext([track('y')])
    expect(audios[0].loads).toBe(loads)
    engine.next()
    expect(engine.getState().current?.id).toBe('y')
    engine.next()
    expect(engine.getState().current?.id).toBe('x')
    engine.next()
    expect(engine.getState().current?.id).toBe('2')
  })

  it('preloads whatever comes next as the queue changes', () => {
    engine.playTrackList(list, 0)
    expect(audios[1].src).toBe('mock://2')
    engine.playNext([track('x')])
    expect(audios[1].src).toBe('mock://x')
    engine.clearQueued()
    expect(audios[1].src).toBe('mock://2')
  })

  it('removing the only song stops playback', () => {
    engine.playTrackList([track('1')], 0)
    engine.removeAt(0)
    expect(engine.getState()).toMatchObject({ current: null, playing: false, index: -1 })
    expect(audios[0].paused).toBe(true)
  })

  it('setVolume clamps 0..1 and notifies subscribers', () => {
    let notified = 0
    engine.subscribe(() => notified++)
    engine.setVolume(2)
    expect(engine.getState().volume).toBe(1)
    engine.setVolume(-1)
    expect(engine.getState().volume).toBe(0)
    expect(notified).toBeGreaterThan(0)
  })
})

describe('AudioEngine stream-error recovery', () => {
  let engine: AudioEngine
  let audios: FakeAudio[]
  beforeEach(() => {
    ;({ engine, audios } = newEngine())
  })

  it('repeat=one + active error: stays on same track, does not infinite-loop', () => {
    engine.playTrackList(list, 1)
    engine.cycleRepeat() // off -> all
    engine.cycleRepeat() // all -> one
    expect(engine.getState().repeat).toBe('one')
    const indexBefore = engine.getState().index

    audios[0].fire('error')

    // index must NOT advance
    expect(engine.getState().index).toBe(indexBefore)
    // second error (simulating reload also failed) should stop, not loop
    audios[0].fire('error')
    expect(engine.getState().playing).toBe(false)
    expect(engine.getState().index).toBe(indexBefore)
  })

  it('repeat!==one + active error: skips to next track', () => {
    engine.playTrackList(list, 0)
    expect(engine.getState().repeat).toBe('off')

    audios[0].fire('error')

    expect(engine.getState().index).toBe(1)
  })

  it('three consecutive active errors (no successful play between): engine stops instead of skipping indefinitely', () => {
    engine.playTrackList(list, 0)

    audios[0].fire('error') // consecutiveErrors=1, skips to index 1
    audios[0].fire('error') // consecutiveErrors=2, skips to index 2
    audios[0].fire('error') // consecutiveErrors=3, should STOP

    expect(engine.getState().playing).toBe(false)
  })

  it('successful play resets counter: 5-track queue — error, error, play, error → skip not stop', () => {
    const longList = [track('a'), track('b'), track('c'), track('d'), track('e')]
    engine.playTrackList(longList, 0)

    audios[0].fire('error') // consecutiveErrors=1, skips → index 1
    audios[0].fire('error') // consecutiveErrors=2, skips → index 2

    // successful play resets counter
    audios[0].paused = false
    audios[0].fire('play')

    // one more error → consecutiveErrors=1, should skip not stop
    audios[0].fire('error')

    // should have advanced (not stopped) since counter reset
    expect(engine.getState().index).toBe(3)
    expect(engine.getState().playing).toBe(true) // still playing (skipped to next)
  })
})

describe('AudioEngine session restore', () => {
  const snap = (over: Partial<Parameters<AudioEngine['restore']>[0]> = {}) => ({
    queue: [track('1'), track('2'), track('3')],
    index: 1,
    positionMs: 400,
    volume: 0.5,
    shuffle: false,
    repeat: 'all' as const,
    ...over,
  })

  it('restores queue, track, position and settings without playing or fetching', () => {
    const { engine, audios: els } = newEngine()
    engine.restore(snap())
    const s = engine.getState()
    expect(s.current?.id).toBe('2')
    expect(s.queue.map((t) => t.id)).toEqual(['1', '2', '3'])
    expect(s.playing).toBe(false)
    expect(s.currentTimeMs).toBe(400)
    expect(s.volume).toBe(0.5)
    expect(s.repeat).toBe('all')
    expect(els[0].src).toBe('') // nothing loaded until play
  })

  it('play after a restore loads the track and resumes from the saved position', () => {
    const { engine, audios: els } = newEngine()
    engine.restore(snap())
    engine.play()
    expect(els[0].src).toContain('2')
    expect(els[0].currentTime).toBeCloseTo(0.4)
    expect(engine.getState().playing).toBe(true)
  })

  it('skipping after a restore starts the next track from the beginning', () => {
    const { engine, audios: els } = newEngine()
    engine.restore(snap())
    engine.next()
    expect(engine.getState().current?.id).toBe('3')
    expect(engine.getState().currentTimeMs).toBe(0)
    expect(els[0].currentTime).toBe(0)
  })

  it('scrubbing before pressing play moves the resume point', () => {
    const { engine, audios: els } = newEngine()
    engine.restore(snap())
    engine.seekMs(800)
    engine.play()
    expect(els[0].currentTime).toBeCloseTo(0.8)
  })

  it('does not overwrite a queue that is already there', () => {
    const { engine } = newEngine()
    engine.playTrackList([track('9')], 0)
    engine.restore(snap())
    expect(engine.getState().current?.id).toBe('9')
  })

  it('adopt replaces a playing queue and resumes where the other device was', () => {
    const { engine, audios: els } = newEngine()
    engine.playTrackList([track('9')], 0)
    engine.adopt(snap(), true)
    const s = engine.getState()
    expect(s.queue.map((t) => t.id)).toEqual(['1', '2', '3'])
    expect(s.current?.id).toBe('2')
    expect(s.playing).toBe(true)
    expect(els[0].src).toContain('2')
    expect(els[0].currentTime).toBeCloseTo(0.4)
  })

  it('adopt without autoplay pauses, ready to resume', () => {
    const { engine, audios: els } = newEngine()
    engine.playTrackList([track('9')], 0)
    engine.adopt(snap(), false)
    expect(engine.getState().playing).toBe(false)
    expect(els[0].paused).toBe(true)
    expect(engine.getState().current?.id).toBe('2')
    engine.play()
    expect(els[0].src).toContain('2')
  })

  it('shows paused when the browser blocks autoplay', async () => {
    const { engine, audios: els } = newEngine()
    els[0].play = () => Promise.reject(Object.assign(new Error('blocked'), { name: 'NotAllowedError' }))
    engine.adopt(snap(), true)
    expect(engine.getState().playing).toBe(true)
    await Promise.resolve()
    await Promise.resolve()
    expect(engine.getState().playing).toBe(false)
  })

  it('adopt of an empty session clears the queue', () => {
    const { engine } = newEngine()
    engine.playTrackList([track('9')], 0)
    engine.adopt(snap({ queue: [], index: -1 }), false)
    expect(engine.getState().current).toBeNull()
    expect(engine.getState().playing).toBe(false)
  })

  it('snapshot round-trips through restore', () => {
    const { engine } = newEngine()
    engine.restore(snap())
    const saved = engine.snapshot()
    expect(saved).toMatchObject(snap())
    const { engine: other } = newEngine()
    other.restore(saved)
    expect(other.snapshot()).toEqual(saved)
  })
})


describe('AudioEngine crossfade', () => {
  let engine: AudioEngine
  let audios: FakeAudio[]
  let mixer: FakeMixer
  beforeEach(() => {
    vi.useFakeTimers()
    mixer = new FakeMixer()
    ;({ engine, audios } = newEngine(mixer))
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  // Move the playing element to `sec` into a 200 s track and tell the engine.
  function at(el: FakeAudio, sec: number) {
    el.duration = 200
    el.currentTime = sec
    el.fire('timeupdate')
  }

  it('is off by default: the track plays to its end', () => {
    engine.playTrackList(list, 0)
    at(audios[0], 199)
    expect(engine.getState().index).toBe(0)
    expect(audios[1].paused).toBe(true)
    expect(mixer.connected.size).toBe(0) // nothing is routed through Web Audio
  })

  it('clamps the crossfade to 0..12 s and reports it in state', () => {
    engine.setCrossfade(30_000)
    expect(engine.getState().crossfadeMs).toBe(12_000)
    engine.setCrossfade(-5)
    expect(engine.getState().crossfadeMs).toBe(0)
  })

  it('routes both elements through the mixer once crossfade is on and playback starts', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 0)
    expect(mixer.connected.has(audios[0])).toBe(true)
    expect(mixer.connected.has(audios[1])).toBe(true)
    expect(mixer.resumed).toBeGreaterThan(0)
  })

  it('starts the next track on the other element as the current one nears its end', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 0)
    at(audios[0], 190) // 10 s left: too early
    expect(engine.getState().index).toBe(0)
    at(audios[0], 195) // 5 s left: fade starts
    const s = engine.getState()
    expect(s.index).toBe(1)
    expect(s.current?.id).toBe('2')
    expect(audios[1].src).toBe('mock://2')
    expect(audios[1].paused).toBe(false)
    expect(audios[1].currentTime).toBe(0)
    expect(mixer.fades).toContainEqual({ el: audios[1], from: 0, to: 1, ms: 5000 })
    expect(mixer.fades).toContainEqual({ el: audios[0], from: 1, to: 0, ms: 5000 })
  })

  it('shortens the fade to the time that is actually left', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 0)
    at(audios[0], 197)
    expect(mixer.fades).toContainEqual({ el: audios[0], from: 1, to: 0, ms: 3000 })
  })

  it('stops the old track after the fade and preloads the one after next on it', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 0)
    at(audios[0], 195)
    expect(audios[0].paused).toBe(false) // still fading out
    vi.advanceTimersByTime(5000)
    expect(audios[0].paused).toBe(true)
    expect(audios[0].src).toBe('mock://3')
    expect(mixer.gains.get(audios[0])).toBe(1) // ready to be faded in next time
  })

  it('ignores the old track ending during the fade', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 0)
    at(audios[0], 195)
    audios[0].fire('ended')
    expect(engine.getState().index).toBe(1)
  })

  it('follows the new element for time, errors and its own end', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 0)
    at(audios[0], 195)
    vi.advanceTimersByTime(5000)
    at(audios[1], 42)
    expect(engine.getState().currentTimeMs).toBe(42_000)
    audios[1].error = { code: 3 } // a broken file, not a lost connection
    audios[1].fire('error')
    expect(engine.getState().index).toBe(2)
  })

  it('pausing mid-fade silences both tracks and resumes only the new one at full level', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 0)
    at(audios[0], 195)
    engine.pause()
    expect(audios[0].paused).toBe(true)
    expect(audios[1].paused).toBe(true)
    engine.play()
    expect(audios[1].paused).toBe(false)
    expect(audios[0].paused).toBe(true)
    expect(mixer.gains.get(audios[1])).toBe(1)
  })

  it('skipping mid-fade drops the old track at once', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 0)
    at(audios[0], 195)
    engine.next()
    expect(engine.getState().index).toBe(2)
    expect(audios[0].paused).toBe(true)
    expect(mixer.gains.get(audios[1])).toBe(1)
  })

  it('does not crossfade on repeat one', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 0)
    engine.cycleRepeat()
    engine.cycleRepeat()
    at(audios[0], 196)
    expect(engine.getState().index).toBe(0)
    expect(audios[1].paused).toBe(true)
  })

  it('does not crossfade past the end of the queue', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 2)
    at(audios[0], 196)
    expect(engine.getState().index).toBe(2)
    expect(audios[1].paused).toBe(true)
  })

  it('does not crossfade tracks shorter than twice the fade', () => {
    engine.setCrossfade(5000)
    engine.playTrackList(list, 0)
    audios[0].duration = 8
    audios[0].currentTime = 4
    audios[0].fire('timeupdate')
    expect(engine.getState().index).toBe(0)
  })

  it('plays normally without a crossfade when the browser has no Web Audio', () => {
    const plain = newEngine(null)
    plain.engine.setCrossfade(5000)
    plain.engine.playTrackList(list, 0)
    plain.audios[0].duration = 200
    plain.audios[0].currentTime = 196
    plain.audios[0].fire('timeupdate')
    expect(plain.engine.getState().index).toBe(0)
    plain.audios[0].fire('ended')
    expect(plain.engine.getState().index).toBe(1)
  })
})

describe('AudioEngine voice-over', () => {
  let engine: AudioEngine
  let audios: FakeAudio[]
  let mixer: FakeMixer
  beforeEach(() => {
    mixer = new FakeMixer()
    ;({ engine, audios } = newEngine(mixer))
  })

  it('plays a line on its own element, on the voice bus, with the music ducked', async () => {
    engine.playTrackList(list, 0)
    const done = engine.speak('mock://line-1')
    const voice = audios[2]
    expect(voice.src).toBe('mock://line-1')
    expect(voice.paused).toBe(false)
    expect(mixer.buses.get(voice)).toBe('voice')
    expect(mixer.connected.has(audios[0])).toBe(true) // music routed even with crossfade off
    expect(mixer.ducks.at(-1)).toEqual({ level: 0.25, ms: 400 })
    voice.fire('ended')
    await done
    expect(mixer.ducks.at(-1)).toEqual({ level: 1, ms: 800 })
    expect(engine.getState().speaking).toBe(false)
  })

  it('reports speaking in state while a line plays', () => {
    engine.playTrackList(list, 0)
    void engine.speak('mock://line-1')
    expect(engine.getState().speaking).toBe(true)
  })

  it('takes a custom duck level', () => {
    engine.playTrackList(list, 0)
    void engine.speak('mock://line-1', { duckTo: 0.5 })
    expect(mixer.ducks.at(-1)).toEqual({ level: 0.5, ms: 400 })
  })

  it('a broken line restores the music and still resolves', async () => {
    engine.playTrackList(list, 0)
    const done = engine.speak('mock://broken')
    audios[2].fire('error')
    await done
    expect(mixer.ducks.at(-1)?.level).toBe(1)
    expect(engine.getState().index).toBe(0) // never touches the queue
  })

  it('a new line cuts off the one playing', async () => {
    engine.playTrackList(list, 0)
    const first = engine.speak('mock://line-1')
    void engine.speak('mock://line-2')
    await first
    expect(audios[2].src).toBe('mock://line-2')
    expect(audios[2].paused).toBe(false)
  })

  it('pausing drops the line and brings the music back up', async () => {
    engine.playTrackList(list, 0)
    const done = engine.speak('mock://line-1')
    engine.pause()
    await done
    expect(audios[2].paused).toBe(true)
    expect(mixer.ducks.at(-1)?.level).toBe(1)
    expect(engine.getState().speaking).toBe(false)
  })

  it('without Web Audio, lowers the element volume instead and restores it', async () => {
    const plain = newEngine(null)
    plain.engine.setVolume(0.8)
    plain.engine.playTrackList(list, 0)
    const done = plain.engine.speak('mock://line-1')
    expect(plain.audios[0].volume).toBeCloseTo(0.2)
    plain.audios[2].fire('ended')
    await done
    expect(plain.audios[0].volume).toBeCloseTo(0.8)
  })
})

describe('AudioEngine gapless track changes', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  // The next song sits fully loaded on the second element.
  function ready(durations = 200) {
    const made = newEngine()
    const songs = ['1', '2', '3'].map((id) => ({ ...track(id), durationMs: durations * 1000 }))
    made.engine.playTrackList(songs, 0)
    made.audios[1].readyState = 4
    made.audios[0].duration = durations
    return made
  }

  it('starts the preloaded element instead of loading the next song again', () => {
    const { engine, audios } = ready()
    const loads = audios[1].loads
    audios[0].fire('ended')
    expect(engine.getState().current?.id).toBe('2')
    expect(audios[1].paused).toBe(false)
    expect(audios[1].loads).toBe(loads)
    expect(audios[0].src).toBe('mock://3') // the freed element warms up the one after
  })

  it('skipping uses the preloaded song too, and silences the old one', () => {
    const { engine, audios } = ready()
    engine.next()
    expect(audios[1].paused).toBe(false)
    expect(audios[0].paused).toBe(true)
  })

  it('starts the next song just before the current one ends', () => {
    const { engine, audios } = ready()
    audios[0].currentTime = 199
    audios[0].fire('timeupdate')
    vi.advanceTimersByTime(900)
    expect(engine.getState().current?.id).toBe('1')
    audios[0].currentTime = 199.94
    vi.advanceTimersByTime(60)
    expect(engine.getState().current?.id).toBe('2')
    expect(audios[1].paused).toBe(false)
    expect(audios[0].paused).toBe(false) // its last moment plays out
    audios[0].fire('ended') // the old element no longer drives the queue
    expect(engine.getState().current?.id).toBe('2')
    vi.advanceTimersByTime(500)
    expect(audios[0].src).toBe('mock://3')
  })

  it('does not hand over early when the length is in doubt', () => {
    const { engine, audios } = ready()
    audios[0].duration = 150 // the header says 150 s, the library 200 s
    audios[0].currentTime = 149
    audios[0].fire('timeupdate')
    vi.advanceTimersByTime(2000)
    expect(engine.getState().current?.id).toBe('1')
  })

  it('pausing or seeking back cancels a planned handover', () => {
    for (const act of ['pause', 'seek'] as const) {
      const { engine, audios } = ready()
      audios[0].currentTime = 199
      audios[0].fire('timeupdate')
      if (act === 'pause') engine.pause()
      else engine.seekMs(10_000)
      vi.advanceTimersByTime(2000)
      expect(engine.getState().current?.id).toBe('1')
    }
  })

  it('falls back to the element a tap unlocked when the browser blocks the other', async () => {
    const { engine, audios } = ready()
    audios[1].play = () => Promise.reject(Object.assign(new Error('blocked'), { name: 'NotAllowedError' }))
    audios[0].fire('ended')
    await vi.advanceTimersByTimeAsync(0)
    expect(engine.getState()).toMatchObject({ playing: true })
    expect(engine.getState().current?.id).toBe('2')
    expect(audios[0].src).toBe('mock://2')
    expect(audios[0].paused).toBe(false)
  })
})

describe('AudioEngine dropped streams', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  function midSong() {
    const made = newEngine()
    made.engine.playTrackList(['1', '2'].map((id) => ({ ...track(id), durationMs: 200_000 })), 0)
    made.audios[0].duration = 200
    made.audios[0].currentTime = 80
    made.audios[0].fire('timeupdate')
    return made
  }

  it('picks the song up where it stopped', () => {
    const { engine, audios } = midSong()
    audios[0].error = { code: 2 }
    audios[0].fire('error')
    expect(engine.getState()).toMatchObject({ playing: true, reconnecting: true })
    audios[0].currentTime = 0
    vi.advanceTimersByTime(500)
    expect(audios[0].currentTime).toBe(80)
    audios[0].fire('playing')
    expect(engine.getState()).toMatchObject({ playing: true, reconnecting: false, currentTimeMs: 80_000 })
    expect(engine.getState().current?.id).toBe('1')
  })

  it('keeps the place through repeated failures, then pauses there instead of skipping', () => {
    const { engine, audios } = midSong()
    for (let i = 0; i < 7; i++) {
      audios[0].fire('error')
      audios[0].currentTime = 0
      audios[0].fire('timeupdate')
      vi.advanceTimersByTime(20_000)
    }
    expect(engine.getState()).toMatchObject({ playing: false, reconnecting: false, currentTimeMs: 80_000 })
    expect(engine.getState().current?.id).toBe('1')
    engine.play()
    expect(audios[0].currentTime).toBe(80)
    expect(engine.getState().playing).toBe(true)
  })

  it('reconnects at once when the browser comes back online', () => {
    const { engine, audios } = midSong()
    audios[0].fire('error')
    const loads = audios[0].loads
    engine.reconnectNow()
    expect(audios[0].loads).toBe(loads + 1)
  })

  it('pausing while reconnecting stops trying', () => {
    const { engine, audios } = midSong()
    audios[0].fire('error')
    const loads = audios[0].loads
    engine.pause()
    vi.advanceTimersByTime(60_000)
    expect(audios[0].loads).toBe(loads)
    expect(engine.getState()).toMatchObject({ playing: false, currentTimeMs: 80_000 })
  })

  it('asks for the stream again when the browser cannot seek in it', () => {
    const { engine, audios } = midSong()
    const loads = audios[0].loads
    audios[0].readyState = 4
    Object.assign(audios[0], { seekable: { length: 1, start: () => 0, end: () => 100 } })
    engine.seekMs(90_000)
    expect(audios[0].loads).toBe(loads)
    engine.seekMs(150_000)
    expect(audios[0].loads).toBe(loads + 1)
    expect(audios[0].currentTime).toBe(150)
    expect(audios[0].paused).toBe(false)
  })
})

describe('AudioEngine levels and sleep', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('turns a loud song down and leaves others alone', () => {
    const { engine, audios } = newEngine()
    engine.setNormalize(true)
    engine.setTrackGain('1', -6)
    engine.playTrackList(list, 0)
    expect(audios[0].volume).toBeCloseTo(0.501, 2)
    expect(audios[1].volume).toBe(1) // song 2 has no gain yet
    engine.setVolume(0.5)
    expect(audios[0].volume).toBeCloseTo(0.25, 2)
    expect(engine.getState().volume).toBe(0.5)
    engine.setNormalize(false)
    expect(audios[0].volume).toBe(0.5)
  })

  it('never asks an element for more than full volume', () => {
    const { engine, audios } = newEngine()
    engine.setNormalize(true)
    engine.setTrackGain('1', 9)
    engine.playTrackList(list, 0)
    expect(audios[0].volume).toBe(1)
    engine.setVolume(0.3) // room to raise it now
    expect(audios[0].volume).toBeCloseTo(0.3 * 2.818, 2)
  })

  it('eases into a gain that arrives while the song plays', () => {
    const { engine, audios } = newEngine()
    engine.setNormalize(true)
    engine.playTrackList(list, 0)
    engine.setTrackGain('1', -6)
    vi.advanceTimersByTime(200)
    expect(audios[0].volume).toBeGreaterThan(0.6)
    expect(audios[0].volume).toBeLessThan(0.9)
    vi.advanceTimersByTime(400)
    expect(audios[0].volume).toBeCloseTo(0.501, 2)
  })

  it('stops after the current song, with the next one lined up', () => {
    const { engine, audios } = newEngine()
    engine.playTrackList(list, 0)
    engine.setStopAfterCurrent(true)
    audios[0].fire('ended')
    expect(engine.getState()).toMatchObject({ playing: false, stopAfterCurrent: false })
    expect(engine.getState().current?.id).toBe('2')
  })

  it('fades out, pauses and restores the level', () => {
    const { engine, audios } = newEngine()
    engine.playTrackList(list, 0)
    engine.fadeOutAndPause(1000)
    vi.advanceTimersByTime(500)
    expect(audios[0].volume).toBeGreaterThan(0.3)
    expect(audios[0].volume).toBeLessThan(0.7)
    vi.advanceTimersByTime(600)
    expect(engine.getState().playing).toBe(false)
    expect(audios[0].volume).toBe(1)
  })
})
