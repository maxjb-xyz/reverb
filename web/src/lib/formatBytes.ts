/** Storage size for people: "840 MB", "12.4 GB". */
export function formatBytes(n: number): string {
  if (n < 1e6) return `${Math.ceil(n / 1000)} KB`
  if (n < 1e9) return `${Math.round(n / 1e6)} MB`
  return `${(n / 1e9).toFixed(1)} GB`
}
