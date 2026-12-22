import type { BrowseFilter, LibraryDecade, LibraryGenre, LibraryMood } from './browseApi'

/** One genre, decade or mood of the library, as shown on tiles and pages. */
export interface BrowseGroup {
  kind: 'genre' | 'decade' | 'mood'
  key: string
  label: string
  /** The word above the title. */
  kindLabel: string
  description?: string
  tracks: number
  coverArtId: string
  filter: Pick<BrowseFilter, 'genre' | 'decade' | 'mood'>
}

export const genreGroup = (g: LibraryGenre): BrowseGroup => ({
  kind: 'genre',
  key: g.key,
  label: g.label,
  kindLabel: 'Genre',
  tracks: g.tracks,
  coverArtId: g.coverArtId,
  filter: { genre: g.key },
})

export const decadeGroup = (d: LibraryDecade): BrowseGroup => ({
  kind: 'decade',
  key: String(d.decade),
  label: `${d.decade}s`,
  kindLabel: 'Decade',
  tracks: d.tracks,
  coverArtId: d.coverArtId,
  filter: { decade: d.decade },
})

export const moodGroup = (m: LibraryMood): BrowseGroup => ({
  kind: 'mood',
  key: m.key,
  label: m.label,
  kindLabel: 'Mood',
  description: m.description,
  tracks: m.tracks,
  coverArtId: m.coverArtId,
  filter: { mood: m.key },
})

export const groupPath = (g: BrowseGroup) => `/browse/${g.kind}/${encodeURIComponent(g.key)}`

/** A steady colour for a group: dark enough for white text. */
export function groupColor(g: BrowseGroup): string {
  let h = 0
  for (const c of g.kind + g.key) h = (h * 31 + c.charCodeAt(0)) % 360
  return `hsl(${h} 45% 30%)`
}
