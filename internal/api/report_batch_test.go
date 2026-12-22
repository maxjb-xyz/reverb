package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/play"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/scrobble"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/taste"
)

type reportEnv struct {
	srv     *Server
	st      *store.Store
	auth    *auth.Service
	cookie  *http.Cookie
	ownerID string
}

// newReportEnv is a server with plays, listens and scrobbling, and an owner who
// has linked Last.fm.
func newReportEnv(t *testing.T) reportEnv {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/report.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	authSvc, tok := seededAuthToken(t, st)
	users, err := authSvc.ListUsers(context.Background())
	if err != nil || len(users) == 0 {
		t.Fatalf("users: %v %v", users, err)
	}
	cat := catalog.NewService(st.Q(), time.Now, uuid.NewString)
	srv := NewServer(Deps{
		Auth:       authSvc,
		Search:     registry.NewRegistry("search"),
		Downloader: registry.NewRegistry("downloader"),
		Play:       play.NewService(st.Q(), cat, time.Now, uuid.NewString),
		Taste:      taste.NewService(st.Q(), cat, time.Now, uuid.NewString),
		Scrobble:   scrobble.NewService(st.Q(), &fakeScrobbler{}, cfgConfigured, time.Now, uuid.NewString),
	})
	seedLink(t, st, users[0].ID)
	return reportEnv{srv, st, authSvc, &http.Cookie{Name: sessionCookie, Value: tok}, users[0].ID}
}

func (e reportEnv) count(t *testing.T, table, userID string) int {
	t.Helper()
	var n int
	if err := e.st.DB().QueryRow("SELECT COUNT(*) FROM "+table+" WHERE user_id = ?", userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e reportEnv) post(t *testing.T, cookie *http.Cookie, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, e.srv, cookie, http.MethodPost, "/api/v1"+path, body)
}

func batchResults(t *testing.T, rec *httptest.ResponseRecorder) []reportResult {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("batch = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Results []reportResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Results
}

func playItem(id string, playedAt int64, ms int) string {
	return fmt.Sprintf(`{"clientId":%q,"title":"Hurt","artist":"Johnny Cash","album":"IV","durationMs":218000,"msPlayed":%d,"completed":%t,"playedAt":%d}`,
		id, ms, ms > 210000, playedAt)
}

func listenItem(id string, startedAt int64) string {
	return fmt.Sprintf(`{"clientId":%q,"title":"Hurt","artist":"Johnny Cash","durationMs":218000,"msPlayed":4000,"outcome":"skip_early","startedAt":%d}`, id, startedAt)
}

func idOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		ID string `json:"id"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.ID == "" {
		t.Fatalf("want 200 with an id, got %d: %s", rec.Code, rec.Body.String())
	}
	return out.ID
}

func TestPlay_RepeatWithClientIDCountsOnce(t *testing.T) {
	e := newReportEnv(t)
	body := `{"ClientID":"play-0001","Title":"Hurt","Artist":"Johnny Cash","DurationMs":218000,"MsPlayed":109000}`
	first := idOf(t, e.post(t, e.cookie, "/plays", body))
	if again := idOf(t, e.post(t, e.cookie, "/plays", body)); again != first {
		t.Fatalf("repeat id = %s, want %s", again, first)
	}
	if p, q := e.count(t, "plays", e.ownerID), e.count(t, "scrobble_queue", e.ownerID); p != 1 || q != 1 {
		t.Fatalf("plays=%d scrobbles=%d, want 1 and 1", p, q)
	}
	// Without an id every request counts, as before.
	legacy := `{"Title":"Hurt","Artist":"Johnny Cash","DurationMs":218000,"MsPlayed":109000}`
	e.post(t, e.cookie, "/plays", legacy)
	e.post(t, e.cookie, "/plays", legacy)
	if p := e.count(t, "plays", e.ownerID); p != 3 {
		t.Fatalf("plays = %d, want 3", p)
	}
	if rec := e.post(t, e.cookie, "/plays", `{"ClientID":"bad id","Title":"x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id = %d, want 400", rec.Code)
	}
}

func TestListen_RepeatWithClientIDCountsOnce(t *testing.T) {
	e := newReportEnv(t)
	body := listenItem("listen-0001", time.Now().Unix()-60)
	first := idOf(t, e.post(t, e.cookie, "/listens", body))
	if again := idOf(t, e.post(t, e.cookie, "/listens", body)); again != first {
		t.Fatalf("repeat id = %s, want %s", again, first)
	}
	if n := e.count(t, "listen_events", e.ownerID); n != 1 {
		t.Fatalf("listens = %d, want 1", n)
	}
}

func TestReports_ConcurrentRepeatsCountOnce(t *testing.T) {
	e := newReportEnv(t)
	at := time.Now().Unix() - 300
	for _, c := range []struct{ path, body string }{
		{"/plays", fmt.Sprintf(`{"ClientID":"same-0001","Title":"Hurt","Artist":"Johnny Cash","DurationMs":218000,"MsPlayed":109000,"PlayedAt":%d}`, at)},
		{"/listens", listenItem("same-0001", at)},
	} {
		const n = 8
		recs := make([]*httptest.ResponseRecorder, n)
		var wg sync.WaitGroup
		for i := range recs {
			wg.Go(func() { recs[i] = e.post(t, e.cookie, c.path, c.body) })
		}
		wg.Wait()
		want := idOf(t, recs[0])
		for _, r := range recs {
			if got := idOf(t, r); got != want {
				t.Fatalf("%s: ids differ: %s and %s", c.path, got, want)
			}
		}
	}
	for table, want := range map[string]int{"plays": 1, "scrobble_queue": 1, "listen_events": 1} {
		if n := e.count(t, table, e.ownerID); n != want {
			t.Errorf("%s = %d, want %d", table, n, want)
		}
	}
}

// The same client id from another user is their own play. It neither returns
// nor changes the first user's.
func TestReports_ClientIDsAreScopedToTheUser(t *testing.T) {
	e := newReportEnv(t)
	other := newAuthedUser(t, e.srv, e.st, "other", "other-pass-12345")
	var otherID string
	users, _ := e.auth.ListUsers(context.Background())
	for _, u := range users {
		if u.ID != e.ownerID {
			otherID = u.ID
		}
	}
	at := time.Now().Unix() - 300

	mine := batchResults(t, e.post(t, e.cookie, "/plays/batch", `{"items":[`+playItem("shared-id-1", at, 109000)+`]}`))
	theirs := batchResults(t, e.post(t, other, "/plays/batch", `{"items":[`+playItem("shared-id-1", at, 217000)+`]}`))
	if theirs[0].Status != reportRecorded || theirs[0].ID == mine[0].ID {
		t.Fatalf("other user's result = %+v, owner's = %+v", theirs[0], mine[0])
	}
	if got := playMsPlayed(t, e.st, e.ownerID); got != 109000 {
		t.Fatalf("owner's msPlayed = %d, want 109000 (untouched)", got)
	}
	a := batchResults(t, e.post(t, e.cookie, "/listens/batch", `{"items":[`+listenItem("shared-id-1", at)+`]}`))
	b := batchResults(t, e.post(t, other, "/listens/batch", `{"items":[`+listenItem("shared-id-1", at)+`]}`))
	if b[0].Status != reportRecorded || a[0].ID == b[0].ID {
		t.Fatalf("listens: %+v %+v", a[0], b[0])
	}
	if e.count(t, "plays", otherID) != 1 || e.count(t, "listen_events", otherID) != 1 {
		t.Fatal("other user's reports were not stored for them")
	}
}

func TestPlaysBatch_PerItemResults(t *testing.T) {
	e := newReportEnv(t)
	now := time.Now().Unix()
	items := []string{
		playItem("batch-0001", now-300, 109000),
		`{"clientId":"batch-0002","title":"x","playedAt":"yesterday"}`, // wrong type
		`"not an object"`,
		playItem("batch-0001", now-300, 109000),                        // repeat inside the batch
		playItem("no", now-300, 1),                                     // bad id
		playItem("", now-300, 1),                                       // no id
		playItem("batch-0003", 0, 1),                                   // no time
		playItem("batch-0004", now+3*86400, 1),                         // far future
		playItem("batch-0005", now*1000, 1),                            // milliseconds
		playItem("batch-0006", now-300, -5),                            // negative
		`{"clientId":"batch-0007","artist":"x","playedAt":1719000000}`, // no title
		playItem("batch-0008", now-200*86400, 217000),                  // long offline
	}
	res := batchResults(t, e.post(t, e.cookie, "/plays/batch", `{"items":[`+strings.Join(items, ",")+`]}`))
	want := []string{
		reportRecorded, reportRejected, reportRejected, reportDuplicate, reportRejected, reportRejected,
		reportRejected, reportRejected, reportRejected, reportRejected, reportRejected, reportRecorded,
	}
	if len(res) != len(want) {
		t.Fatalf("%d results, want %d", len(res), len(want))
	}
	for i, r := range res {
		if r.Status != want[i] || r.Index != i || (r.Status == reportRejected) != (r.Error != "") {
			t.Errorf("item %d = %+v, want %s", i, r, want[i])
		}
	}
	if res[0].ID == "" || res[3].ID != res[0].ID || res[1].ClientID != "batch-0002" {
		t.Errorf("ids not echoed: %+v", res)
	}
	if n := e.count(t, "plays", e.ownerID); n != 2 {
		t.Errorf("plays = %d, want 2", n)
	}
	// The 200-day-old play is history, but too old for Last.fm.
	if n := e.count(t, "scrobble_queue", e.ownerID); n != 1 {
		t.Errorf("scrobbles = %d, want 1", n)
	}
}

// A play sent before it ended can be sent again with the final time.
func TestPlaysBatch_ResendRaisesFinalTime(t *testing.T) {
	e := newReportEnv(t)
	at := time.Now().Unix() - 300
	for _, ms := range []int{109000, 217000, 120000} {
		batchResults(t, e.post(t, e.cookie, "/plays/batch", `{"items":[`+playItem("final-0001", at, ms)+`]}`))
		if ms == 109000 {
			continue
		}
		if got := playMsPlayed(t, e.st, e.ownerID); got != 217000 {
			t.Fatalf("after sending %d: msPlayed = %d, want 217000", ms, got)
		}
	}
	if n := e.count(t, "scrobble_queue", e.ownerID); n != 1 {
		t.Fatalf("scrobbles = %d, want 1", n)
	}
}

func TestPlaysBatch_DeletedPlayStaysDeleted(t *testing.T) {
	e := newReportEnv(t)
	body := `{"items":[` + playItem("delete-0001", time.Now().Unix()-300, 109000) + `]}`
	id := batchResults(t, e.post(t, e.cookie, "/plays/batch", body))[0].ID
	do(t, e.srv, e.cookie, http.MethodDelete, "/api/v1/plays/"+id, "")
	if r := batchResults(t, e.post(t, e.cookie, "/plays/batch", body))[0]; r.Status != reportDuplicate {
		t.Fatalf("late retry = %+v", r)
	}
	if n := e.count(t, "plays", e.ownerID); n != 0 {
		t.Fatalf("deleted play came back: %d", n)
	}
}

// If the scrobble cannot be queued the play is rolled back too, so the retry
// stores both.
func TestPlaysBatch_PlayAndScrobbleAreStoredTogether(t *testing.T) {
	e := newReportEnv(t)
	body := `{"items":[` + playItem("atomic-0001", time.Now().Unix()-300, 109000) + `]}`
	if _, err := e.st.DB().Exec(`CREATE TRIGGER boom BEFORE INSERT ON scrobble_queue BEGIN SELECT RAISE(ABORT, 'secret detail'); END`); err != nil {
		t.Fatal(err)
	}
	r := batchResults(t, e.post(t, e.cookie, "/plays/batch", body))[0]
	if r.Status != reportError || r.ID != "" || strings.Contains(r.Error, "secret") {
		t.Fatalf("result = %+v", r)
	}
	if n := e.count(t, "plays", e.ownerID) + e.count(t, "client_receipts", e.ownerID); n != 0 {
		t.Fatalf("%d rows left behind", n)
	}
	if _, err := e.st.DB().Exec(`DROP TRIGGER boom`); err != nil {
		t.Fatal(err)
	}
	if r := batchResults(t, e.post(t, e.cookie, "/plays/batch", body))[0]; r.Status != reportRecorded {
		t.Fatalf("retry = %+v", r)
	}
	if p, q := e.count(t, "plays", e.ownerID), e.count(t, "scrobble_queue", e.ownerID); p != 1 || q != 1 {
		t.Fatalf("plays=%d scrobbles=%d, want 1 and 1", p, q)
	}
}

func TestReportBatch_HandsBackTheRestWhenTheDatabaseFails(t *testing.T) {
	e := newReportEnv(t)
	if _, err := e.st.DB().Exec(`CREATE TRIGGER boom BEFORE INSERT ON listen_events BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	var items []string
	for i := range 6 {
		items = append(items, listenItem(fmt.Sprintf("stuck-%04d", i), time.Now().Unix()))
	}
	for i, r := range batchResults(t, e.post(t, e.cookie, "/listens/batch", `{"items":[`+strings.Join(items, ",")+`]}`)) {
		if r.Status != reportError || r.ClientID != fmt.Sprintf("stuck-%04d", i) {
			t.Errorf("item %d = %+v", i, r)
		}
	}
}

func TestListensBatch_PerItemResults(t *testing.T) {
	e := newReportEnv(t)
	now := time.Now().Unix()
	items := []string{
		listenItem("listen-b-1", now-86400),
		`{"clientId":"listen-b-2","title":"x","outcome":"loved","startedAt":1719000000}`,
		listenItem("listen-b-1", now-86400),
		listenItem("listen-b-3", 0),
		listenItem("listen-b-4", now+3*86400),
	}
	res := batchResults(t, e.post(t, e.cookie, "/listens/batch", `{"items":[`+strings.Join(items, ",")+`]}`))
	for i, want := range []string{reportRecorded, reportRejected, reportDuplicate, reportRejected, reportRejected} {
		if res[i].Status != want {
			t.Errorf("item %d = %+v, want %s", i, res[i], want)
		}
	}
	if n := e.count(t, "listen_events", e.ownerID); n != 1 {
		t.Fatalf("listens = %d, want 1", n)
	}
}

func TestReportBatch_WholeRequestErrors(t *testing.T) {
	e := newReportEnv(t)
	item := playItem("whole-0001", time.Now().Unix(), 1)
	for _, path := range []string{"/plays/batch", "/listens/batch"} {
		for name, c := range map[string]struct {
			body string
			want int
		}{
			"empty":        {`{"items":[]}`, http.StatusBadRequest},
			"not json":     {`{"items":`, http.StatusBadRequest},
			"too many":     {`{"items":[` + strings.Repeat("{},", maxReportItems) + `{}]}`, http.StatusBadRequest},
			"too large":    {`{"items":["` + strings.Repeat("a", maxReportBytes) + `"]}`, http.StatusRequestEntityTooLarge},
			"another user": {`{"userId":"someone-else","items":[` + item + `]}`, http.StatusUnauthorized},
		} {
			if rec := e.post(t, e.cookie, path, c.body); rec.Code != c.want {
				t.Errorf("%s %s = %d, want %d", path, name, rec.Code, c.want)
			}
		}
		if rec := e.post(t, &http.Cookie{Name: sessionCookie, Value: "bogus"}, path, `{"items":[`+item+`]}`); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s signed out = %d, want 401", path, rec.Code)
		}
	}
	if n := e.count(t, "plays", e.ownerID); n != 0 {
		t.Fatalf("plays = %d, want 0", n)
	}
	if r := batchResults(t, e.post(t, e.cookie, "/plays/batch", `{"userId":"`+e.ownerID+`","items":[`+item+`]}`))[0]; r.Status != reportRecorded {
		t.Fatalf("own userId: %+v", r)
	}
	bare := NewServer(Deps{Auth: e.auth, Search: registry.NewRegistry("search"), Downloader: registry.NewRegistry("downloader")})
	for _, path := range []string{"/plays/batch", "/listens/batch"} {
		if rec := do(t, bare, e.cookie, http.MethodPost, "/api/v1"+path, `{"items":[]}`); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s without a service = %d, want 503", path, rec.Code)
		}
	}
}
