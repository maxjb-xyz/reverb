// Package report holds the checks shared by play and listen reports: the ids
// clients use to make a retry safe, and what counts as a believable report.
package report

import (
	"errors"
	"regexp"
	"time"
)

// Kinds of report a client id can belong to.
const (
	KindPlay   = "play"
	KindListen = "listen"
)

const (
	// maxAhead is how far ahead of the server a client's clock may run. A time
	// within it is treated as "now"; anything later is refused.
	maxAhead = 24 * time.Hour
	// earliest is 2020-01-01. An older time comes from a clock that was never set.
	earliest = 1_577_836_800
	// maxMs bounds song length and listened time.
	maxMs = 24 * 60 * 60 * 1000
	// maxText bounds each text field, in bytes.
	maxText = 2000
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,64}$`)

// ValidID reports whether id is an acceptable client id: 8 to 64 letters,
// digits, dots, underscores, colons or hyphens. A UUID fits.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// CheckTime validates a client-reported unix time in seconds and returns the
// time to store. Old times are fine: the play may have happened offline.
func CheckTime(at int64, now time.Time) (int64, error) {
	switch {
	case at <= 0:
		return 0, errors.New("time is required, in unix seconds")
	case at < earliest:
		return 0, errors.New("time is too far in the past")
	case at > now.Add(maxAhead).Unix():
		return 0, errors.New("time is in the future")
	}
	return min(at, now.Unix()), nil
}

// CheckMs validates a song length or listened time.
func CheckMs(ms int) error {
	if ms < 0 || ms > maxMs {
		return errors.New("milliseconds out of range")
	}
	return nil
}

// CheckText validates the length of text fields.
func CheckText(fields ...string) error {
	for _, f := range fields {
		if len(f) > maxText {
			return errors.New("text is too long")
		}
	}
	return nil
}
