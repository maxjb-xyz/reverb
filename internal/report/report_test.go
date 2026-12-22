package report

import (
	"strings"
	"testing"
	"time"
)

func TestValidID(t *testing.T) {
	for _, id := range []string{"12345678", "9F1C2B7E-0A3D-4E57-9B8A-0C1D2E3F4A5B", "ios:play_1.2", strings.Repeat("a", 64)} {
		if !ValidID(id) {
			t.Errorf("ValidID(%q) = false", id)
		}
	}
	for _, id := range []string{"", "short", strings.Repeat("a", 65), "has space 1", "new\nline-1234", "12345678\n", "café-12345"} {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true", id)
		}
	}
}

func TestCheckTime(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		at, want int64
		ok       bool
	}{
		{now.Unix() - 5, now.Unix() - 5, true},
		{now.Unix() - 300*86400, now.Unix() - 300*86400, true}, // long offline
		{now.Unix() + 60, now.Unix(), true},                    // fast clock
		{now.Unix() + 2*86400, 0, false},
		{now.UnixMilli(), 0, false},
		{0, 0, false},
		{-1, 0, false},
		{86400, 0, false}, // unset clock
	} {
		got, err := CheckTime(c.at, now)
		if got != c.want || (err == nil) != c.ok {
			t.Errorf("CheckTime(%d) = %d, %v", c.at, got, err)
		}
	}
}

func TestCheckMsAndText(t *testing.T) {
	if CheckMs(0) != nil || CheckMs(3_600_000) != nil || CheckMs(-1) == nil || CheckMs(maxMs+1) == nil {
		t.Error("CheckMs bounds wrong")
	}
	if CheckText("ok", strings.Repeat("a", maxText)) != nil || CheckText("ok", strings.Repeat("a", maxText+1)) == nil {
		t.Error("CheckText bounds wrong")
	}
}
