package main

import (
	"context"
	"testing"

	"github.com/maxjb-xyz/reverb/internal/wiring"
)

// The library index files tracks under the backend they came from, so the
// name must follow a reload together with the library.
func TestReloader_LibraryIdentityFollowsReload(t *testing.T) {
	next := "builtin"
	r := newServiceReloaderFunc(func(context.Context) (wiring.ServiceBundle, error) {
		return wiring.ServiceBundle{LibraryIdentity: next}, nil
	})
	if got := r.libraryIdentity(); got != "" {
		t.Fatalf("before the first publish = %q", got)
	}
	for _, want := range []string{"builtin", "external:http://nd"} {
		next = want
		if _, _, _, _, _, err := r.Reload(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := r.libraryIdentity(); got != want {
			t.Fatalf("identity = %q, want %q", got, want)
		}
	}
}
