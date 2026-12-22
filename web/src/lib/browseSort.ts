import type { BrowseFilter } from './browseApi'

interface SortChoice {
  value: string
  label: string
  filter: Pick<BrowseFilter, 'sort' | 'order'>
}

const added: SortChoice = { value: 'added', label: 'Recently added', filter: { sort: 'added' } }
const title: SortChoice = { value: 'title', label: 'Title, A to Z', filter: { sort: 'title' } }
const titleDown: SortChoice = { value: 'title-desc', label: 'Title, Z to A', filter: { sort: 'title', order: 'desc' } }
const artist: SortChoice = { value: 'artist', label: 'Artist', filter: { sort: 'artist' } }
const year: SortChoice = { value: 'year', label: 'Newest release', filter: { sort: 'year' } }
const yearUp: SortChoice = { value: 'year-asc', label: 'Oldest release', filter: { sort: 'year', order: 'asc' } }

/** The orders each list offers. The first is its default. */
export const SORTS = {
  albums: [added, title, titleDown, artist, year, yearUp],
  songs: [title, titleDown, artist, added, year, yearUp],
  artists: [
    { ...title, label: 'Name, A to Z' },
    { ...titleDown, label: 'Name, Z to A' },
    added,
  ],
} satisfies Record<string, SortChoice[]>

export type SortedList = keyof typeof SORTS

/** The choice with this value, or the list's default. */
export function sortChoice(list: SortedList, value: string | null): SortChoice {
  return SORTS[list].find((s) => s.value === value) ?? SORTS[list][0]
}
