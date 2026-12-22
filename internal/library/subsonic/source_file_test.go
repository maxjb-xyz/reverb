package subsonic

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
)

func sourceAdapter(t *testing.T, reply *string) *Adapter {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"subsonic-response":` + *reply + `}`))
	}))
	t.Cleanup(srv.Close)
	a := New().WithHTTPClient(srv.Client())
	if err := a.Init(map[string]any{"url": srv.URL, "username": "u", "password": "p"}); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestSourceFile_LocalVersionFollowsTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "b.flac")
	if err := os.WriteFile(path, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	reply := `{"status":"ok","song":{"id":"t1","path":"b.flac","suffix":"flac","bitRate":900}}`
	a := sourceAdapter(t, &reply).WithLocalMusicDir(dir)
	first, err := a.SourceFile(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	if first.Path != path || first.Suffix != "flac" || first.BitRate != 900 {
		t.Fatalf("got %+v", first)
	}
	if again, _ := a.SourceFile(context.Background(), "t1"); again.Version != first.Version {
		t.Fatal("version changed on its own")
	}
	// Same size, later edit.
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if edited, _ := a.SourceFile(context.Background(), "t1"); edited.Version == first.Version {
		t.Fatal("version did not change with the file")
	}
}

func TestSourceFile_RemoteVersionFollowsTheServer(t *testing.T) {
	reply := `{"status":"ok","song":{"id":"t1","path":"b.flac","suffix":"flac","size":100,"created":"2024-01-01T00:00:00Z"}}`
	a := sourceAdapter(t, &reply)
	first, err := a.SourceFile(context.Background(), "t1")
	if err != nil || first.Path != "" || first.Version == "" {
		t.Fatalf("got %+v, %v", first, err)
	}
	reply = `{"status":"ok","song":{"id":"t1","path":"b.flac","suffix":"flac","size":101,"created":"2024-01-01T00:00:00Z"}}`
	if second, _ := a.SourceFile(context.Background(), "t1"); second.Version == first.Version {
		t.Fatal("version did not change with the size")
	}
}

func TestSourceFile_Errors(t *testing.T) {
	reply := `{"status":"failed","error":{"code":70,"message":"data not found"}}`
	a := sourceAdapter(t, &reply)
	if _, err := a.SourceFile(context.Background(), "gone"); !errors.Is(err, core.ErrLibraryItemNotFound) {
		t.Fatalf("unknown track: %v", err)
	}
	reply = `{"status":"failed","error":{"code":40,"message":"wrong password"}}`
	if _, err := a.SourceFile(context.Background(), "t1"); err == nil || errors.Is(err, core.ErrLibraryItemNotFound) {
		t.Fatalf("wrong password: %v", err)
	}
}
