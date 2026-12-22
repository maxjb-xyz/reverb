/** One qualified play, as the player knows it. */
export interface PlayInput {
  libraryTrackId: string
  title: string
  artist: string
  album: string
  isrc?: string
  durationMs: number
  msPlayed: number
  completed: boolean
  /** When the play started, in unix seconds. */
  playedAt: number
}

/** How much of a recorded play was finally heard. */
export interface PlayProgress {
  msPlayed: number
  completed: boolean
}
