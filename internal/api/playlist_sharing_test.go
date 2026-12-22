package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/download"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/playlistshare"
	"github.com/maxjb-xyz/reverb/internal/playlistsync"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/wiring"
)

// shareEnv is a server with a real database and playlist service. Only the
// outside world is faked: the playlist source, matching and downloading.
type shareEnv struct {
	srv    *Server
	st     *store.Store
	auth   *auth.Service
	bus    *events.Bus
	dl     *recordingDownloader
	tokens map[string]string // by username
	ids    map[string]string
}

type noMatch struct{}

func (noMatch) Match(context.Context, core.ExternalResult) (core.MatchResult, error) {
	return core.MatchResult{Status: core.MatchNotInLibrary}, nil
}

type recordingDownloader struct {
	mu   sync.Mutex
	reqs []core.DownloadRequest
}

func (d *recordingDownloader) Enqueue(_ context.Context, r core.DownloadRequest) (core.DownloadJob, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reqs = append(d.reqs, r)
	return core.DownloadJob{ID: "j"}, nil
}

func (d *recordingDownloader) take() []core.DownloadRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.reqs
	d.reqs = nil
	return out
}

type oneSource struct{}

func (oneSource) ParsePlaylistID(raw string) (string, bool) {
	return strings.CutPrefix(raw, "spotify:playlist:")
}

func (oneSource) GetPlaylist(_ context.Context, id string) (core.ExternalPlaylist, error) {
	return core.ExternalPlaylist{Source: "spotify", ExternalID: id, Name: "Upstream", Tracks: []core.ExternalResult{
		{Source: "spotify", ExternalID: "up1", Title: "up1", Artist: "A"},
	}}, nil
}

// The people of the matrix. "everyone" has a playlist shared with the whole
// server; "stranger" has nothing. "limited" is a collaborator who may not
// download, "bare" one without any capability.
var cast = map[string]string{
	"ann": "role-user", "carl": "role-user", "vera": "role-user", "sam": "role-user", "limited": "role-requester",
}

func newShareEnv(t *testing.T) *shareEnv {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/share.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	e := &shareEnv{st: st, bus: events.New(), dl: &recordingDownloader{}, tokens: map[string]string{}, ids: map[string]string{}}
	e.auth, e.tokens["admin"] = seededAuthToken(t, st)
	ctx := context.Background()
	var owner string
	if err := st.DB().QueryRow(`SELECT id FROM users WHERE is_owner = 1`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	e.ids["admin"] = owner
	for name, role := range cast {
		e.addUser(t, name, role)
	}
	bare, err := e.auth.CreateRole(ctx, "Listener", []string{})
	if err != nil {
		t.Fatal(err)
	}
	e.addUser(t, "bare", bare)
	svc := playlistsync.NewService(oneSource{}, noMatch{}, e.dl, wiring.NewSyncStore(st.Q()), nil,
		func() int64 { return time.Now().Unix() }, uuid.NewString, nil)
	e.srv = NewServer(Deps{
		Auth: e.auth, Events: e.bus, Sync: svc, PlaylistOwner: st.Q(), DataDir: t.TempDir(),
		Search: registry.NewRegistry("search"), Downloader: registry.NewRegistry("downloader"),
	})
	return e
}

func (e *shareEnv) addUser(t *testing.T, name, role string) {
	t.Helper()
	ctx := context.Background()
	id, err := e.auth.CreateUser(ctx, name, "pw123456", role)
	if err != nil {
		t.Fatal(err)
	}
	e.ids[name] = id
	if e.tokens[name], err = e.auth.CreateSession(ctx, id); err != nil {
		t.Fatal(err)
	}
}

func (e *shareEnv) do(as, method, path, body string) *httptest.ResponseRecorder {
	return send(e.srv, method, "/api/v1"+path, body, withBearer(e.tokens[as]))
}

func (e *shareEnv) must(t *testing.T, as, method, path, body string, want int, out any) {
	t.Helper()
	rec := e.do(as, method, path, body)
	if rec.Code != want {
		t.Fatalf("%s %s %s = %d %s, want %d", as, method, path, rec.Code, rec.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

// playlist makes one owned by ann with the songs s1 and s2.
func (e *shareEnv) playlist(t *testing.T) string {
	t.Helper()
	var det core.SyncedPlaylistDetail
	e.must(t, "ann", "POST", "/playlists", `{"name":"Mix"}`, 201, &det)
	for _, s := range []string{"s1", "s2"} {
		e.must(t, "ann", "POST", "/playlists/"+det.ID+"/tracks", trackBody(s), 200, nil)
	}
	return det.ID
}

func (e *shareEnv) share(t *testing.T, id string, everyone bool, roles map[string]string) {
	t.Helper()
	body := playlistshare.Sharing{Everyone: everyone}
	for name, role := range roles {
		body.Members = append(body.Members, playlistshare.Member{ID: e.ids[name], Role: role})
	}
	b, _ := json.Marshal(body)
	e.must(t, "ann", "PUT", "/playlists/"+id+"/sharing", string(b), 200, nil)
}

func trackBody(id string) string {
	return fmt.Sprintf(`{"source":"spotify","externalId":%q,"title":%q,"artist":"A"}`, id, id)
}

func (e *shareEnv) detail(t *testing.T, as, id string) core.SyncedPlaylistDetail {
	t.Helper()
	var det core.SyncedPlaylistDetail
	e.must(t, as, "GET", "/playlists/"+id, "", 200, &det)
	return det
}

func titles(det core.SyncedPlaylistDetail) []string {
	out := []string{}
	for _, t := range det.Tracks {
		out = append(out, t.Title)
	}
	return out
}

func coverUpload() (string, string) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	p, _ := w.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="image"; filename="c.png"`}, "Content-Type": {"image/png"},
	})
	_, _ = p.Write([]byte("\x89PNG\r\n\x1a\n0000"))
	_ = w.Close()
	return b.String(), w.FormDataContentType()
}

// playlistRoute is one route on an existing playlist, with the status each kind
// of person gets.
type playlistRoute struct {
	method, pattern, body string
	want                  map[string]int
}

// Who is who: ann owns it, carl collaborates, vera views, sam sees it because
// it is shared with everyone, or not at all ("stranger").
func expect(owner, collaborator, viewer, everyone, stranger, admin int) map[string]int {
	return map[string]int{"owner": owner, "collaborator": collaborator, "viewer": viewer, "everyone": everyone, "stranger": stranger, "admin": admin}
}

func playlistRoutes() []playlistRoute {
	view := expect(200, 200, 200, 200, 404, 200)
	edit := expect(200, 200, 403, 403, 404, 200)
	manage := expect(200, 403, 403, 403, 404, 200)
	return []playlistRoute{
		{"GET", "/playlists/{id}", "", view},
		{"GET", "/playlists/{id}/cover", "", view},
		{"POST", "/playlists/{id}/copy", "", expect(201, 201, 201, 201, 404, 201)},
		{"POST", "/playlists/{id}/download-missing", "", view},
		// Only people it is shared with by name have a share to give up.
		{"POST", "/playlists/{id}/leave", "", expect(409, 200, 200, 409, 404, 409)},
		{"POST", "/playlists/{id}/tracks", trackBody("new"), edit},
		{"DELETE", "/playlists/{id}/tracks", "?source=spotify&externalId=s1", edit},
		{"PUT", "/playlists/{id}/tracks/order", `{"order":[{"source":"spotify","externalId":"s2"}]}`, edit},
		{"PUT", "/playlists/{id}", `{"name":"New name"}`, manage},
		{"DELETE", "/playlists/{id}", "", manage},
		{"POST", "/playlists/{id}/cover", "cover", manage},
		{"PUT", "/playlists/{id}/settings", `{"syncEnabled":false,"intervalSec":60,"autoDownload":true}`, manage},
		{"GET", "/playlists/{id}/sharing", "", manage},
		{"PUT", "/playlists/{id}/sharing", `{"everyone":true,"members":[]}`, manage},
		{"POST", "/playlists/{id}/sync", "", manage},
	}
}

func (e *shareEnv) call(r playlistRoute, as, id string) *httptest.ResponseRecorder {
	path := strings.Replace(r.pattern, "{id}", id, 1)
	switch {
	case r.body == "cover":
		body, ct := coverUpload()
		return send(e.srv, r.method, "/api/v1"+path, body, func(req *http.Request) {
			withBearer(e.tokens[as])(req)
			req.Header.Set("Content-Type", ct)
		})
	case strings.HasPrefix(r.body, "?"):
		return e.do(as, r.method, path+r.body, "")
	}
	return e.do(as, r.method, path, r.body)
}

func TestPlaylistPermissionMatrix(t *testing.T) {
	e := newShareEnv(t)
	people := map[string]string{"owner": "ann", "collaborator": "carl", "viewer": "vera", "everyone": "sam", "stranger": "sam", "admin": "admin"}
	for _, r := range playlistRoutes() {
		for kind, want := range r.want {
			t.Run(r.method+" "+r.pattern+" as "+kind, func(t *testing.T) {
				id := e.playlist(t)
				if strings.HasSuffix(r.pattern, "/cover") {
					e.call(playlistRoute{method: "POST", pattern: "/playlists/{id}/cover", body: "cover"}, "ann", id)
				}
				e.share(t, id, kind == "everyone", map[string]string{"carl": "collaborator", "vera": "viewer"})
				before := e.stored(t, id)
				rec := e.call(r, people[kind], id)
				if rec.Code != want {
					t.Fatalf("got %d %s, want %d", rec.Code, rec.Body, want)
				}
				if want >= 400 && e.stored(t, id) != before {
					t.Fatal("a refused call changed the playlist")
				}
				// A hidden playlist and a missing one must look the same.
				if want == 404 {
					if missing := e.call(r, people[kind], "no-such-playlist"); missing.Code != 404 || missing.Body.String() != rec.Body.String() {
						t.Fatalf("hidden: %s, missing: %d %s", rec.Body, missing.Code, missing.Body)
					}
				}
			})
		}
	}
}

// stored is everything saved about a playlist, for comparing.
func (e *shareEnv) stored(t *testing.T, id string) string {
	t.Helper()
	var s string
	if err := e.st.DB().QueryRow(`SELECT COALESCE((SELECT name || cover_url || tracks_json || shared_everyone || auto_download || sync_interval_sec FROM synced_playlists WHERE id = ?1), 'gone')
		|| (SELECT COUNT(*) FROM playlist_members WHERE playlist_id = ?1)`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// A new route on a playlist has to be added to the matrix.
func TestMatrixCoversEveryPlaylistRoute(t *testing.T) {
	e := newShareEnv(t)
	routes, ok := e.srv.Handler().(chi.Routes)
	if !ok {
		t.Fatal("the handler doesn't list its routes")
	}
	covered := map[string]bool{}
	for _, r := range playlistRoutes() {
		covered[r.method+" /api/v1"+r.pattern] = true
	}
	found := 0
	if err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.HasPrefix(route, "/api/v1/playlists/{id}") {
			found++
			if !covered[method+" "+route] {
				t.Errorf("%s %s isn't in the permission matrix", method, route)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if found != len(covered) {
		t.Errorf("the server has %d playlist routes, the matrix %d", found, len(covered))
	}
}

func TestPlaylistRoutesNeedASession(t *testing.T) {
	e := newShareEnv(t)
	id := e.playlist(t)
	e.share(t, id, true, nil)
	e.tokens["nobody"] = "nope"
	for _, r := range append(playlistRoutes(), playlistRoute{method: "GET", pattern: "/people"}, playlistRoute{method: "GET", pattern: "/playlists"}) {
		if rec := e.call(r, "nobody", id); rec.Code != 401 {
			t.Errorf("%s %s = %d, want 401", r.method, r.pattern, rec.Code)
		}
	}
}

// Someone without create_playlists can listen and leave, and nothing else, even
// as a collaborator.
func TestSharingDoesNotGrantCapabilities(t *testing.T) {
	e := newShareEnv(t)
	id := e.playlist(t)
	e.share(t, id, false, map[string]string{"bare": "collaborator"})
	det := e.detail(t, "bare", id)
	if det.CanEdit || det.CanManage || det.Role != "collaborator" {
		t.Fatalf("sharing = %+v", det.PlaylistSharing)
	}
	for _, r := range playlistRoutes() {
		want := 403
		switch r.method + r.pattern {
		case "GET/playlists/{id}", "POST/playlists/{id}/leave":
			want = 200
		case "GET/playlists/{id}/cover":
			want = 404 // there is none
		}
		if strings.HasSuffix(r.pattern, "/leave") {
			continue // last, below
		}
		if rec := e.call(r, "bare", id); rec.Code != want {
			t.Errorf("%s %s = %d, want %d", r.method, r.pattern, rec.Code, want)
		}
	}
	e.must(t, "bare", "GET", "/people", "", 403, nil)
	e.must(t, "bare", "POST", "/playlists/"+id+"/leave", "", 200, nil)
	e.must(t, "bare", "GET", "/playlists/"+id, "", 404, nil)
}

// Nothing a playlist route does downloads for someone without auto_approve,
// whoever owns the playlist.
func TestPlaylistRoutesNeverDownloadWithoutAutoApprove(t *testing.T) {
	e := newShareEnv(t)
	id := e.playlist(t)
	e.share(t, id, false, map[string]string{"limited": "collaborator", "carl": "collaborator"})
	e.dl.take()

	e.must(t, "limited", "POST", "/playlists/"+id+"/tracks", trackBody("x"), 200, nil)
	e.must(t, "limited", "POST", "/playlists/"+id+"/download-missing", "", 403, nil)
	var mine core.SyncedPlaylistDetail
	e.must(t, "limited", "POST", "/playlists/"+id+"/copy", "", 201, &mine)
	e.must(t, "limited", "POST", "/playlists/"+mine.ID+"/download-missing", "", 403, nil)
	e.must(t, "limited", "POST", "/playlists/import", `{"url":"spotify:playlist:PL"}`, 200, nil)
	e.must(t, "limited", "DELETE", "/playlists/"+mine.ID, "", 200, nil)

	var synced core.SyncedPlaylistDetail
	e.must(t, "limited", "POST", "/playlists/import-synced", `{"url":"spotify:playlist:PL2","downloadMissing":true}`, 200, &synced)
	settings := "/playlists/" + synced.ID + "/settings"
	e.must(t, "limited", "PUT", settings, `{"syncEnabled":true,"intervalSec":3600,"autoDownload":true}`, 403, nil)
	e.must(t, "limited", "PUT", settings, `{"syncEnabled":true,"intervalSec":3600,"autoDownload":false}`, 200, nil)
	// An admin turned it on. The owner can keep it, but their sync downloads nothing.
	e.must(t, "admin", "PUT", settings, `{"syncEnabled":true,"intervalSec":3600,"autoDownload":true}`, 200, nil)
	e.must(t, "limited", "PUT", settings, `{"syncEnabled":true,"intervalSec":7200,"autoDownload":true}`, 200, nil)
	e.must(t, "limited", "POST", "/playlists/"+synced.ID+"/sync", "", 200, nil)
	if got := e.dl.take(); len(got) != 0 {
		t.Fatalf("downloaded %+v", got)
	}

	// Someone who may, on a playlist that isn't theirs: in their own name.
	e.must(t, "carl", "POST", "/playlists/"+id+"/tracks", trackBody("y"), 200, nil)
	if got := e.dl.take(); len(got) != 1 || got[0].InitiatedBy != e.ids["carl"] {
		t.Fatalf("downloads = %+v", got)
	}
}

func TestPlaylistListShowsWhatIsShared(t *testing.T) {
	e := newShareEnv(t)
	private, named, open := e.playlist(t), e.playlist(t), e.playlist(t)
	e.share(t, named, false, map[string]string{"carl": "collaborator", "vera": "viewer"})
	e.share(t, open, true, map[string]string{"carl": "viewer"})
	type row struct {
		vis, role    string
		edit, manage bool
	}
	for as, want := range map[string]map[string]row{
		"ann":  {private: {"private", "owner", true, true}, named: {"people", "owner", true, true}, open: {"everyone", "owner", true, true}},
		"carl": {named: {"people", "collaborator", true, false}, open: {"everyone", "viewer", false, false}},
		"vera": {named: {"people", "viewer", false, false}, open: {"everyone", "viewer", false, false}},
		"sam":  {open: {"everyone", "viewer", false, false}},
		// Admins can open every playlist, but aren't shown the private ones.
		"admin": {open: {"everyone", "viewer", true, true}},
	} {
		var list []core.SyncedPlaylist
		e.must(t, as, "GET", "/playlists", "", 200, &list)
		got := map[string]row{}
		for _, p := range list {
			got[p.ID] = row{p.Visibility, p.Role, p.CanEdit, p.CanManage}
			if p.OwnerName != "ann" || p.OwnerID != e.ids["ann"] || p.TrackCount != 2 {
				t.Errorf("%s: %+v", as, p)
			}
			if d := e.detail(t, as, p.ID); d.PlaylistSharing != p.PlaylistSharing {
				t.Errorf("%s: detail says %+v, list %+v", as, d.PlaylistSharing, p.PlaylistSharing)
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s sees %v, want %v", as, got, want)
		}
	}
	// An admin opening a private one has rights but no role.
	if s := e.detail(t, "admin", private).PlaylistSharing; s.Role != "" || !s.CanEdit || !s.CanManage {
		t.Errorf("admin on a private playlist: %+v", s)
	}
}

func TestSharingRequests(t *testing.T) {
	e := newShareEnv(t)
	id := e.playlist(t)
	path := "/playlists/" + id + "/sharing"
	var got playlistshare.Sharing
	e.must(t, "ann", "GET", path, "", 200, &got)
	if got.Everyone || got.Members == nil || len(got.Members) != 0 {
		t.Fatalf("a new playlist isn't private: %+v", got)
	}
	member := func(name, role string) string {
		id, ok := e.ids[name]
		if !ok {
			id = name
		}
		return fmt.Sprintf(`{"id":%q,"role":%q}`, id, role)
	}
	e.must(t, "ann", "PUT", path, `{"everyone":false,"members":[`+member("vera", "viewer")+`,`+member("carl", "collaborator")+`]}`, 200, &got)
	if len(got.Members) != 2 || got.Members[0].Username != "carl" || got.Members[1].Role != "viewer" {
		t.Fatalf("sharing = %+v", got)
	}
	for name, body := range map[string]string{
		"unknown person": `{"members":[` + member("ghost", "viewer") + `]}`,
		"unknown role":   `{"members":[` + member("carl", "owner") + `]}`,
		"twice":          `{"members":[` + member("carl", "viewer") + `,` + member("carl", "collaborator") + `]}`,
		"the owner":      `{"members":[` + member("ann", "viewer") + `]}`,
		"not json":       `{`,
	} {
		if rec := e.do("ann", "PUT", path, body); rec.Code != 400 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	e.must(t, "ann", "GET", path, "", 200, &got)
	if len(got.Members) != 2 {
		t.Fatalf("a refused request changed sharing: %+v", got)
	}
	e.must(t, "admin", "PUT", "/playlists/nope/sharing", `{}`, 404, nil)
	e.must(t, "admin", "GET", "/playlists/nope/sharing", "", 404, nil)
	e.must(t, "admin", "POST", "/playlists/nope/copy", "", 404, nil)

	// Taking it back works at once.
	e.must(t, "ann", "PUT", path, `{}`, 200, nil)
	e.must(t, "carl", "GET", "/playlists/"+id, "", 404, nil)
}

func TestSyncedPlaylistsTakeOnlyViewers(t *testing.T) {
	e := newShareEnv(t)
	var det core.SyncedPlaylistDetail
	e.must(t, "ann", "POST", "/playlists/import-synced", `{"url":"spotify:playlist:PL"}`, 200, &det)
	if det.CanEdit || !det.CanManage {
		t.Fatalf("sharing = %+v", det.PlaylistSharing)
	}
	path := "/playlists/" + det.ID + "/sharing"
	e.must(t, "ann", "PUT", path, fmt.Sprintf(`{"members":[{"id":%q,"role":"collaborator"}]}`, e.ids["carl"]), 409, nil)
	e.must(t, "ann", "PUT", path, fmt.Sprintf(`{"members":[{"id":%q,"role":"viewer"}]}`, e.ids["carl"]), 200, nil)
	// A copy is a normal playlist.
	var cp core.SyncedPlaylistDetail
	e.must(t, "carl", "POST", "/playlists/"+det.ID+"/copy", "", 201, &cp)
	if !cp.CanEdit || cp.Role != "owner" || cp.Visibility != "private" || !slices.Equal(titles(cp), []string{"up1"}) {
		t.Fatalf("copy = %+v", cp)
	}
}

func TestPeopleGivesNamesOnly(t *testing.T) {
	e := newShareEnv(t)
	if rec := doPATCH(t, e.srv, "/api/v1/users/"+e.ids["sam"], e.tokens["admin"], `{"disabled":true}`); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	var got []map[string]any
	e.must(t, "vera", "GET", "/people", "", 200, &got)
	var names []string
	for _, p := range got {
		if len(p) != 2 {
			t.Fatalf("says too much: %v", p)
		}
		names = append(names, p["username"].(string))
	}
	if want := []string{"ann", "bare", "carl", "limited", "owner"}; !slices.Equal(names, want) {
		t.Fatalf("people = %v, want %v", names, want)
	}
}

func TestConcurrentAddsLoseNothing(t *testing.T) {
	e := newShareEnv(t)
	id := e.playlist(t)
	e.share(t, id, false, map[string]string{"carl": "collaborator", "limited": "collaborator"})
	var wg sync.WaitGroup
	want := []string{"s1", "s2"}
	for _, who := range []string{"ann", "carl", "limited"} {
		for i := range 8 {
			title := fmt.Sprintf("%s-%d", who, i)
			want = append(want, title)
			wg.Add(1)
			go func() {
				defer wg.Done()
				if rec := e.do(who, "POST", "/playlists/"+id+"/tracks", trackBody(title)); rec.Code != 200 {
					t.Errorf("%s: %d %s", title, rec.Code, rec.Body)
				}
			}()
		}
	}
	wg.Wait()
	det := e.detail(t, "ann", id)
	got := titles(det)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("songs = %v, want %v", got, want)
	}
	for _, tr := range det.Tracks {
		if who, _, ok := strings.Cut(tr.Title, "-"); ok && (tr.AddedBy == nil || tr.AddedBy.Username != who || tr.AddedAt == 0) {
			t.Errorf("%s was added by %+v", tr.Title, tr.AddedBy)
		}
	}
}

func TestImportingTwiceAtOnceMakesOnePlaylist(t *testing.T) {
	e := newShareEnv(t)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := e.do("ann", "POST", "/playlists/import", `{"url":"spotify:playlist:PL"}`); rec.Code != 200 {
				t.Error(rec.Code, rec.Body)
			}
		}()
	}
	wg.Wait()
	e.must(t, "carl", "POST", "/playlists/import", `{"url":"spotify:playlist:PL"}`, 200, nil)
	for _, as := range []string{"ann", "carl"} {
		var list []core.SyncedPlaylist
		e.must(t, as, "GET", "/playlists", "", 200, &list)
		if len(list) != 1 || list[0].Role != "owner" {
			t.Fatalf("%s has %+v", as, list)
		}
	}
}

func TestDeletingAUserUpdatesSharedPlaylists(t *testing.T) {
	e := newShareEnv(t)
	id := e.playlist(t)
	e.share(t, id, false, map[string]string{"admin": "viewer", "carl": "collaborator", "vera": "viewer"})
	e.must(t, "carl", "POST", "/playlists/"+id+"/tracks", trackBody("c"), 200, nil)

	if rec := doDELETE(t, e.srv, "/api/v1/users/"+e.ids["carl"], e.tokens["admin"]); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	det := e.detail(t, "ann", id)
	if last := det.Tracks[2]; last.Title != "c" || last.AddedBy != nil || last.AddedAt == 0 {
		t.Fatalf("carl's song = %+v", last)
	}
	if det.Tracks[0].AddedBy == nil {
		t.Fatal("ann's song lost its name")
	}

	// ann's playlist goes to the server owner, and vera keeps her access.
	if rec := doDELETE(t, e.srv, "/api/v1/users/"+e.ids["ann"], e.tokens["admin"]); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	if s := e.detail(t, "admin", id).PlaylistSharing; s.Role != "owner" || s.Visibility != "people" {
		t.Fatalf("admin: %+v", s)
	}
	if s := e.detail(t, "vera", id).PlaylistSharing; s.Role != "viewer" || s.OwnerName != "owner" {
		t.Fatalf("vera: %+v", s)
	}
}

func TestDeletingAPlaylistRemovesItsCover(t *testing.T) {
	e := newShareEnv(t)
	id := e.playlist(t)
	e.call(playlistRoute{method: "POST", pattern: "/playlists/{id}/cover", body: "cover"}, "ann", id)
	var cp core.SyncedPlaylistDetail
	e.must(t, "ann", "POST", "/playlists/"+id+"/copy", "", 201, &cp)
	if cp.CoverURL != "" {
		t.Fatalf("the copy points at the original's cover: %s", cp.CoverURL)
	}
	e.must(t, "ann", "DELETE", "/playlists/"+id, "", 200, nil)
	if left, _ := os.ReadDir(filepath.Join(e.srv.deps.DataDir, "playlist-covers")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestPlaylistChangesReachOnlyPeopleWhoSeeIt(t *testing.T) {
	e := newShareEnv(t)
	hs := httptest.NewServer(e.srv.Handler())
	defer hs.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id := e.playlist(t)
	e.share(t, id, false, map[string]string{"carl": "collaborator", "vera": "viewer"})

	// changes returns what each person hears about while do runs, up to a marker
	// that everyone gets.
	changes := func(do func()) map[string][]string {
		t.Helper()
		got := map[string][]string{}
		for _, who := range []string{"ann", "carl", "vera", "sam", "admin"} {
			c := dialDevice(t, ctx, hs, e.tokens[who], who)
			defer c.CloseNow()
			// Wait until the socket is subscribed.
			ready := make(chan struct{})
			go func() {
				for {
					select {
					case <-ready:
						return
					case <-time.After(5 * time.Millisecond):
						e.bus.Publish(events.Event{Topic: download.TopicProgress, Payload: core.DownloadEvent{JobID: "hello"}})
					}
				}
			}()
			readUntil(t, ctx, c, func(f wsFrame) bool { return f.Type == download.TopicProgress })
			close(ready)
			got[who] = []string{}
			defer func() {
				readUntil(t, ctx, c, func(f wsFrame) bool {
					if f.Type != playlistshare.TopicChanged {
						return false
					}
					b, _ := json.Marshal(f.Payload)
					var ev map[string]any
					_ = json.Unmarshal(b, &ev)
					if ev["playlistId"] == "end" {
						return true
					}
					if len(ev) != 2 || ev["playlistId"] != id {
						t.Errorf("%s got %s", who, b)
					}
					got[who] = append(got[who], fmt.Sprint(ev["change"]))
					return false
				})
			}()
		}
		do()
		// The marker has to share the topic: order is only kept within one.
		e.bus.Publish(events.Event{Topic: playlistshare.TopicChanged, Payload: core.PlaylistEvent{PlaylistID: "end", Everyone: true}})
		return got
	}
	check := func(name string, got map[string][]string, want map[string][]string) {
		t.Helper()
		for who, g := range got {
			if !slices.Equal(g, want[who]) {
				t.Errorf("%s: %s heard %v, want %v", name, who, g, want[who])
			}
		}
	}
	one := func(s string) []string { return []string{s} }

	check("add", changes(func() {
		e.must(t, "carl", "POST", "/playlists/"+id+"/tracks", trackBody("n"), 200, nil)
	}), map[string][]string{"ann": one("songs"), "carl": one("songs"), "vera": one("songs")})
	check("rename", changes(func() {
		e.must(t, "ann", "PUT", "/playlists/"+id, `{"name":"N"}`, 200, nil)
	}), map[string][]string{"ann": one("details"), "carl": one("details"), "vera": one("details")})
	// The person who loses access is told too, so it disappears for them.
	check("unshare", changes(func() {
		e.share(t, id, false, map[string]string{"vera": "viewer"})
	}), map[string][]string{"ann": one("sharing"), "carl": one("sharing"), "vera": one("sharing")})
	check("leave", changes(func() {
		e.must(t, "vera", "POST", "/playlists/"+id+"/leave", "", 200, nil)
	}), map[string][]string{"ann": one("sharing"), "vera": one("sharing")})
	check("share with everyone", changes(func() { e.share(t, id, true, nil) }),
		map[string][]string{"ann": one("sharing"), "carl": one("sharing"), "vera": one("sharing"), "sam": one("sharing"), "admin": one("sharing")})
	check("delete", changes(func() {
		e.must(t, "ann", "DELETE", "/playlists/"+id, "", 200, nil)
	}), map[string][]string{"ann": one("deleted"), "carl": one("deleted"), "vera": one("deleted"), "sam": one("deleted"), "admin": one("deleted")})
}
