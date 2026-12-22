//go:build race

package libindex

// The race detector slows the pure-Go SQLite many times over, so timed tests
// get more room under it.
const slowdown = 10
