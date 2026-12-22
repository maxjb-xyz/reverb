package subsonic

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/maxjb-xyz/reverb/internal/core"
)

// The address carries a login token that works until the password changes, and
// these errors end up in responses, logs and the index status.
func TestErrorsNeverCarryTheLogin(t *testing.T) {
	ctx := context.Background()
	for name, base := range map[string]string{
		"nobody listening": "http://127.0.0.1:1",
		"bad address":      "http://bad host\x7f",
	} {
		a := &Adapter{client: NewClient(base, "someuser", "pw", nil)}
		_, streamErr := a.Stream(ctx, "t1", core.StreamOpts{}, "")
		_, coverErr := a.CoverArt(ctx, "c1", 0)
		_, artistErr := a.GetArtist(ctx, "a1")
		for _, err := range []error{streamErr, coverErr, artistErr} {
			if err == nil {
				t.Fatalf("%s: no error", name)
			}
			if s := err.Error(); strings.Contains(s, "someuser") || strings.Contains(s, "t=") || strings.Contains(s, "s=") {
				t.Errorf("%s: login in error: %s", name, s)
			}
		}
	}
	// What went wrong stays visible to errors.As and errors.Is.
	a := &Adapter{client: NewClient("http://127.0.0.1:1", "u", "p", nil)}
	_, err := a.GetArtist(ctx, "a1")
	var op *net.OpError
	if !errors.As(err, &op) {
		t.Errorf("cause lost: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := a.GetArtist(cctx, "a1"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancellation lost: %v", err)
	}
}
