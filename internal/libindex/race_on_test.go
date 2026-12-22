//go:build race

package libindex

// The race detector slows the pure-Go SQLite many times over, so big tests use a
// library this many times smaller under it.
const slowdown = 50
