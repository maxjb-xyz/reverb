package api

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"

	"github.com/maxjb-xyz/reverb/internal/analysis"
	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/discord"
	"github.com/maxjb-xyz/reverb/internal/discover"
	"github.com/maxjb-xyz/reverb/internal/dj"
	"github.com/maxjb-xyz/reverb/internal/download"
	"github.com/maxjb-xyz/reverb/internal/engine"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/follow"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/library/lyrics"
	"github.com/maxjb-xyz/reverb/internal/likes"
	"github.com/maxjb-xyz/reverb/internal/mixes"
	"github.com/maxjb-xyz/reverb/internal/notification"
	"github.com/maxjb-xyz/reverb/internal/play"
	"github.com/maxjb-xyz/reverb/internal/playback"
	"github.com/maxjb-xyz/reverb/internal/playlistshare"
	"github.com/maxjb-xyz/reverb/internal/playlistsync"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/request"
	"github.com/maxjb-xyz/reverb/internal/scrobble"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/taste"
	"github.com/maxjb-xyz/reverb/internal/transcode"
	"github.com/maxjb-xyz/reverb/internal/wiring"
)

// specUncovered lists the operations whose successful answer TestSpecMatchesHandlers
// does not check, and why. A new route goes in specCalls, or here.
var specUncovered = map[string]string{
	"connectEvents": "not HTTP: TestSpecMatchesSocketMessages checks its messages",
	"getTrackPeaks": "only the empty 204: the peaks need ffmpeg and a real audio file",
}

// A specCall is one request and the operation it should be. $name in the path
// and body stands for something kept from an earlier answer.
type specCall struct {
	op   string
	path string // without /api/v1
	body string
	want int    // 200 when zero
	keep string // "name=field": keep a field of the answer. The field may be a.b or 0.a.
	as   string // user; the owner when empty. "-" sends no session.
}

const jsonTrack = `"title":"Halo","artist":"Beyoncé","album":"Fierce","isrc":"USSM10804556","durationMs":261000`

var specCalls = []specCall{
	{op: "getSetupStatus", path: "/setup/status", as: "-"},
	{op: "getHealth", path: "/health", as: "-"},
	{op: "getVersion", path: "/version", as: "-"},
	{op: "getOpenApiDocument", path: "/openapi.yaml", as: "-"},
	{op: "getPendingRestart", path: "/config/pending-restart"},

	// Accounts and administration.
	{op: "updateRegistrationPolicy", path: "/settings/registration", body: `{"signupEnabled":true,"invitesEnabled":true,"defaultRoleId":"role-user"}`},
	{op: "getRegistrationPolicy", path: "/settings/registration"},
	{op: "getRegistrationStatus", path: "/auth/registration-status", as: "-"},
	{op: "signUp", path: "/auth/signup", as: "-", body: `{"username":"sue","password":"pw123456","device":{"name":"Sue's phone","kind":"phone"}}`, keep: "sue=token"},
	{op: "login", path: "/auth/login", as: "-", body: `{"username":"bob","password":"pw123456"}`},
	{op: "login", path: "/auth/login", as: "-", body: `{"username":"bob","password":"pw123456","device":{"name":"Bob's phone"}}`},
	{op: "getMe", path: "/me"},
	{op: "getAccount", path: "/account"},
	{op: "changeUsername", path: "/account/profile", body: `{"username":"boss"}`},
	{op: "changePassword", path: "/account/password", body: `{"current":"pw123456","new":"pw1234567"}`},
	{op: "listSessions", path: "/account/sessions", as: "bob", keep: "session=sessions.1.id"},
	{op: "endSession", path: "/account/sessions/$session", as: "bob"},
	{op: "logoutOtherSessions", path: "/account/logout-all", as: "bob"},
	{op: "listCapabilities", path: "/capabilities"},
	{op: "createRole", path: "/roles", want: 201, body: `{"name":"Listener","capabilities":[]}`, keep: "role=id"},
	{op: "listRoles", path: "/roles"},
	{op: "updateRole", path: "/roles/$role", body: `{"name":"Listener","capabilities":["request"]}`},
	{op: "createUser", path: "/users", want: 201, body: `{"username":"tom","password":"pw123456","roleId":"$role"}`, keep: "tom=id"},
	{op: "listUsers", path: "/users"},
	{op: "updateUser", path: "/users/$tom", body: `{"disabled":true}`},
	{op: "resetUserPassword", path: "/users/$tom/password", body: `{"password":"pw1234567"}`},
	{op: "deleteUser", path: "/users/$tom"},
	{op: "deleteRole", path: "/roles/$role"},
	{op: "createInvite", path: "/invites", want: 201, body: `{"roleId":"role-user","expiresAt":4102444800}`, keep: "invite=id"},
	{op: "createInvite", path: "/invites", want: 201, body: `{}`},
	{op: "listInvites", path: "/invites"},
	{op: "deleteInvite", path: "/invites/$invite", want: 204},

	// Settings and adapters.
	{op: "getSettings", path: "/settings"},
	{op: "getAppearance", path: "/settings/appearance", as: "bob"},
	{op: "updateSettings", path: "/settings", body: `{"accentColor":"#ff8800","dynamicBackground":true,"maxPendingRequestsPerUser":5}`},
	{op: "listAdapterTypes", path: "/adapters/available"},
	{op: "createAdapter", path: "/adapters", want: 201, body: `{"type":"search","name":"fake","enabled":true,"priority":1,"config":{"url":"http://x","token":"t"}}`, keep: "adapter=data.id"},
	{op: "listAdapters", path: "/adapters"},
	{op: "updateAdapter", path: "/adapters/$adapter", body: `{"name":"fake","enabled":false,"priority":2,"config":{"url":"http://y"}}`},
	{op: "testAdapter", path: "/adapters/test", body: `{"name":"fake","config":{"url":"http://x","token":"t"}}`},
	{op: "deleteAdapter", path: "/adapters/$adapter"},
	{op: "updateLastfmSettings", path: "/admin/integrations/lastfm", want: 204, body: `{"apiKey":"k","apiSecret":"s"}`},
	{op: "getLastfmSettings", path: "/admin/integrations/lastfm"},
	{op: "getDiscordSettings", path: "/admin/integrations/discord"},
	{op: "updateDiscordSettings", path: "/admin/integrations/discord", body: `{"token":"abc.def.ghijklmnopqrstuvwxyz"}`},
	{op: "getDiscordLink", path: "/discord/link"},
	{op: "createDiscordLinkCode", path: "/discord/link-code"},
	{op: "unlinkDiscord", path: "/discord/link", want: 204},

	// The library.
	{op: "getLibraryStatus", path: "/library/status"},
	{op: "getLibraryChanges", path: "/library/changes?limit=1", keep: "cursor=cursor"},
	{op: "getLibraryChanges", path: "/library/changes?since=$cursor"},
	{op: "searchLibrary", path: "/library/search?q=halo"},
	{op: "searchLibrary", path: "/library/search?q=nothingatall"},
	{op: "listArtists", path: "/library/artists?limit=10"},
	{op: "listArtists", path: "/library/artists"},
	{op: "getArtist", path: "/library/artist/ar1"},
	{op: "listAlbums", path: "/library/albums?limit=10"},
	{op: "listAlbums", path: "/library/albums"},
	{op: "getAlbum", path: "/library/album/al1"},
	{op: "listTracks", path: "/library/tracks"},
	{op: "listGenres", path: "/library/genres"},
	{op: "listDecades", path: "/library/decades"},
	{op: "listMoods", path: "/library/moods"},
	{op: "getTrackLyrics", path: "/library/track/t1/lyrics?title=Halo&artist=Beyonce"},
	{op: "getTrackPeaks", path: "/library/track/t1/peaks", want: 204},
	{op: "getCollection", path: "/collection"},

	// Media.
	{op: "streamTrack", path: "/stream/t1"},
	{op: "streamTrack", path: "/stream/t1?quality=low"},
	{op: "headTrackStream", path: "/stream/t1"},
	{op: "getCover", path: "/cover/c1?size=300"},
	{op: "headCover", path: "/cover/c1"},
	{op: "signMedia", path: "/media/sign", body: `{"items":[{"kind":"stream","id":"t1","quality":"low"},{"kind":"cover","id":"c1","size":300}]}`},

	// Online sources.
	{op: "searchEverywhere", path: "/search/everywhere?q=halo&type=track"},
	{op: "getArtistPage", path: "/artist/deezer/1"},
	{op: "getArtistProfile", path: "/artist/deezer/1/profile"},
	{op: "streamArtistCoverage", path: "/artist/deezer/1/coverage"},
	{op: "getAlbumPage", path: "/album/deezer/al1"},

	// Downloads and requests.
	{op: "createDownload", path: "/downloads", body: `{"source":"deezer","externalId":"9",` + jsonTrack + `}`},
	{op: "createDownloads", path: "/downloads/batch", body: `{"tracks":[{"source":"deezer","externalId":"10",` + jsonTrack + `}]}`},
	{op: "listDownloads", path: "/downloads"},
	{op: "getDownloadQueue", path: "/downloads/queue"},
	{op: "pauseDownloads", path: "/downloads/pause"},
	{op: "resumeDownloads", path: "/downloads/resume"},
	{op: "retryDownload", path: "/downloads/job-9/retry", body: `{}`},
	{op: "cancelDownload", path: "/downloads/job-9/cancel"},
	{op: "clearDownload", path: "/downloads/done/clear"},
	{op: "clearDownloads", path: "/downloads/clear", body: `{}`},
	{op: "createRequest", path: "/requests", as: "bob", body: `{"source":"deezer","externalId":"1",` + jsonTrack + `,"kind":"track","coverUrl":"https://x/1.jpg"}`, keep: "req1=id"},
	{op: "createRequests", path: "/requests/batch", as: "bob", body: `{"items":[{"source":"deezer","externalId":"2",` + jsonTrack + `},{"source":"deezer","externalId":"3",` + jsonTrack + `}]}`, keep: "req2=requests.0.id"},
	{op: "listMyRequests", path: "/requests/mine", as: "bob", keep: "req3=0.id"},
	{op: "denyRequest", path: "/requests/$req1/deny", body: `{"reason":"no"}`},
	{op: "approveRequest", path: "/requests/$req2/approve"},
	{op: "createRequest", path: "/requests", as: "bob", body: `{"source":"deezer","externalId":"4",` + jsonTrack + `}`, keep: "req4=id"},
	{op: "cancelRequest", path: "/requests/$req4/cancel", as: "bob"},
	{op: "listRequests", path: "/requests"},
	{op: "listRequests", path: "/requests?status=pending"},
	{op: "listNotifications", path: "/notifications", as: "bob"},
	{op: "markNotificationsRead", path: "/notifications/read", as: "bob", body: `{}`},

	// Playlists.
	{op: "createPlaylist", path: "/playlists", want: 201, body: `{"name":"Mine"}`, keep: "pl=id"},
	{op: "addPlaylistTrack", path: "/playlists/$pl/tracks", body: `{"source":"deezer","externalId":"1",` + jsonTrack + `}`},
	{op: "addPlaylistTrack", path: "/playlists/$pl/tracks", body: `{"source":"library","externalId":"t2","title":"Halo of Flies","artist":"Alice Cooper"}`},
	{op: "reorderPlaylist", path: "/playlists/$pl/tracks/order", body: `{"order":[{"source":"library","externalId":"t2"},{"source":"deezer","externalId":"1"}]}`},
	{op: "renamePlaylist", path: "/playlists/$pl", body: `{"name":"Still mine"}`},
	{op: "uploadPlaylistCover", path: "/playlists/$pl/cover", body: "cover"},
	{op: "getPlaylistCover", path: "/playlists/$pl/cover"},
	{op: "listPeople", path: "/people", keep: "person=0.id"},
	{op: "updatePlaylistSharing", path: "/playlists/$pl/sharing", body: `{"everyone":true,"members":[{"id":"$bobID","role":"collaborator"}]}`},
	{op: "getPlaylistSharing", path: "/playlists/$pl/sharing"},
	{op: "listPlaylists", path: "/playlists"},
	{op: "listPlaylists", path: "/playlists", as: "bob"},
	{op: "getPlaylist", path: "/playlists/$pl"},
	{op: "getPlaylist", path: "/playlists/$pl", as: "bob"},
	{op: "copyPlaylist", path: "/playlists/$pl/copy", want: 201, as: "bob"},
	{op: "leavePlaylist", path: "/playlists/$pl/leave", as: "bob"},
	{op: "removePlaylistTrack", path: "/playlists/$pl/tracks?source=deezer&externalId=1"},
	{op: "getExternalPlaylist", path: "/playlists/external/spotify/37i9dQZF1DXcBWIGoYBM5M"},
	{op: "importPlaylist", path: "/playlists/import", body: `{"url":"spotify:playlist:aaaaaaaaaaaaaaaaaaaaaa"}`},
	{op: "importSyncedPlaylist", path: "/playlists/import-synced", body: `{"url":"spotify:playlist:bbbbbbbbbbbbbbbbbbbbbb","downloadMissing":false}`, keep: "synced=id"},
	{op: "updatePlaylistSyncing", path: "/playlists/$synced/settings", body: `{"syncEnabled":true,"intervalSec":3600,"autoDownload":false}`},
	{op: "syncPlaylist", path: "/playlists/$synced/sync"},
	{op: "downloadMissingPlaylistTracks", path: "/playlists/$synced/download-missing"},
	{op: "deletePlaylist", path: "/playlists/$synced"},

	// Plays and statistics.
	{op: "recordPlay", path: "/plays", body: `{"LibraryTrackID":"t1","Title":"Halo","Artist":"Beyoncé","Album":"Fierce","DurationMs":261000,"MsPlayed":200000,"Completed":true}`, keep: "play=id"},
	{op: "updatePlay", path: "/plays/$play", want: 204, body: `{"MsPlayed":261000,"Completed":true}`},
	{op: "recordPlays", path: "/plays/batch", body: `{"items":[
		{"clientId":"play-0001","libraryTrackId":"t2","title":"Halo of Flies","artist":"Alice Cooper","album":"Killer","durationMs":500000,"msPlayed":500000,"completed":true,"playedAt":$now},
		{"clientId":"play-0001","title":"Halo of Flies","playedAt":$now},{"clientId":"play-0002","title":"","playedAt":$now}]}`},
	{op: "recordListen", path: "/listens", body: `{"libraryTrackId":"t1",` + jsonTrack + `,"msPlayed":261000,"outcome":"completed","clientId":"listen-0001"}`},
	{op: "recordListen", path: "/listens", want: 204, body: `{"libraryTrackId":"t1",` + jsonTrack + `,"msPlayed":261000,"outcome":"completed"}`},
	{op: "recordListens", path: "/listens/batch", body: `{"items":[{"clientId":"listen-0002","title":"Halo of Flies","artist":"Alice Cooper","msPlayed":1000,"outcome":"skip_early","startedAt":$now}]}`},
	{op: "getStatsSummary", path: "/stats/summary"},
	{op: "getTopTracks", path: "/stats/top/tracks", keep: "canonical=0.CatalogID"},
	{op: "getTopArtists", path: "/stats/top/artists"},
	{op: "getTopAlbums", path: "/stats/top/albums"},
	{op: "getStatsTimeline", path: "/stats/timeline"},
	{op: "getStatsClock", path: "/stats/clock"},
	{op: "getRecentPlays", path: "/stats/recent"},
	{op: "getStatsForItem", path: "/stats/entity?kind=track&id=$canonical"},
	{op: "getStatsForItem", path: "/stats/entity?kind=track&id=never-played"},
	{op: "getPlayCounts", path: "/stats/play-counts", body: `{"tracks":[{"key":"a",` + jsonTrack + `}]}`},
	{op: "deletePlay", path: "/plays/$play", want: 204},
	{op: "startLastfmLink", path: "/scrobble/lastfm/auth-url"},
	{op: "finishLastfmLink", path: "/scrobble/lastfm/complete", body: `{"token":"tok"}`},
	{op: "listScrobbleLinks", path: "/scrobble/links"},
	{op: "setNowPlaying", path: "/scrobble/nowplaying", want: 204, body: `{"title":"Halo","artist":"Beyoncé"}`},
	{op: "unlinkLastfm", path: "/scrobble/lastfm", want: 204},

	// Likes, taste and following.
	{op: "like", path: "/likes", body: `{"kind":"track","libraryId":"t1",` + jsonTrack + `}`, keep: "like=key"},
	{op: "like", path: "/likes", body: `{"kind":"artist","source":"deezer","externalId":"1","title":"Zed"}`},
	{op: "listLikes", path: "/likes"},
	{op: "listLikes", path: "/likes?limit=1&kind=track"},
	{op: "listLikes", path: "/likes?since=", keep: "likes=cursor"},
	{op: "lookUpLikes", path: "/likes/lookup", body: `{"items":[{"id":"a","kind":"track",` + jsonTrack + `},{"id":"b","kind":"artist","title":"Nobody"}]}`},
	{op: "unlike", path: "/likes/track/$like", want: 204},
	{op: "listLikes", path: "/likes?since=$likes"},
	{op: "getTasteProfile", path: "/taste/profile"},
	{op: "addTasteFeedback", path: "/taste/feedback", body: `{"targetKind":"track","libraryTrackId":"t1",` + jsonTrack + `}`, keep: "feedback=targetKey"},
	{op: "listTasteFeedback", path: "/taste/feedback"},
	{op: "removeTasteFeedback", path: "/taste/feedback/track/$feedback", want: 204},
	{op: "followArtist", path: "/following", body: `{"source":"deezer","externalId":"1"}`, keep: "followed=id"},
	{op: "listFollowedArtists", path: "/following"},
	{op: "getFollowStatus", path: "/following/status?source=deezer&externalId=1&name=Zed"},
	{op: "getFollowStatus", path: "/following/status?source=deezer&externalId=99"},
	{op: "listFollowedReleases", path: "/following/releases"},
	{op: "getFollowPrefs", path: "/following/prefs"},
	{op: "updateFollowPrefs", path: "/following/prefs", body: `{"notify":false}`},
	{op: "unfollowArtist", path: "/following/$followed"},

	// Recommendations.
	{op: "getSimilarArtists", path: "/artists/similar?name=Beyoncé"},
	{op: "getSimilarArtists", path: "/artists/similar?name=Nobody"},
	{op: "getNextSongs", path: "/engine/next", body: `{"seed":{"kind":"artist","id":"beyonce"},"n":5,"includeExternal":true}`},
	{op: "getNextSongs", path: "/engine/next", body: `{"seed":{"kind":"genre","id":"nothing like it"}}`},
	{op: "listStationSuggestions", path: "/engine/stations"},
	{op: "listStationGenres", path: "/engine/genres"},
	{op: "getEngineIndexStatus", path: "/engine/index"},
	{op: "rebuildEngineIndex", path: "/engine/index/rebuild", want: 202},
	{op: "getEngineSettings", path: "/engine/settings"},
	{op: "updateEngineSettings", path: "/engine/settings", body: `{"deezer":true}`},
	{op: "getAnalysisStatus", path: "/engine/analysis"},
	{op: "runAnalysis", path: "/engine/analysis/run", want: 202},
	{op: "createMix", path: "/mixes", want: 201, body: `{"name":"Pop","recipe":{"seeds":[{"kind":"artist","id":"beyonce"}],"size":5}}`, keep: "mix=id"},
	{op: "createMix", path: "/mixes", want: 201, body: `{"name":"Anything","recipe":{}}`},
	{op: "listMixes", path: "/mixes"},
	{op: "getMix", path: "/mixes/$mix"},
	{op: "updateMix", path: "/mixes/$mix", body: `{"name":"Pop","recipe":{"lane":"deep-cuts","fromYear":2000,"refresh":"weekly"}}`},
	{op: "refreshMix", path: "/mixes/$mix/refresh"},
	{op: "rebuildDailyMixes", path: "/mixes/daily/rebuild"},
	{op: "deleteMix", path: "/mixes/$mix", want: 204},
	{op: "getDiscoverWeek", path: "/discover"},
	{op: "regenerateDiscoverWeek", path: "/discover/regenerate"},
	{op: "getDiscoverPrefs", path: "/discover/prefs"},
	{op: "updateDiscoverPrefs", path: "/discover/prefs", body: `{"enabled":true,"size":30,"newShare":50,"keepRule":"played"}`},
	{op: "getDiscoverSettings", path: "/discover/settings"},
	{op: "updateDiscoverSettings", path: "/discover/settings", body: `{"downloads":false,"weeklyCap":10}`},

	// The DJ.
	{op: "getDjVoice", path: "/dj/voice"},
	{op: "getDjStatus", path: "/dj/status"},
	{op: "writeDjLine", path: "/dj/line", body: `{"lane":"on-repeat","reason":{"artist":"Beyoncé","play_count":14},"next":[{"title":"Halo","artist":"Beyoncé"}],"hour":21}`},
	{op: "readDjRequest", path: "/dj/request", body: `{"text":"something by Alice Cooper from the seventies"}`},
	{op: "speakDjLine", path: "/dj/say", body: `{"text":"Here is Halo."}`},
	{op: "getDjClip", path: "/dj/clips/0123456789abcdef0123456789abcdef"},

	{op: "logout", path: "/auth/logout", as: "sue"},
}

// specLibrary is a library with everything a real one can offer.
type specLibrary struct{ *indexedLibrary }

func (specLibrary) SourceFile(context.Context, string) (library.SourceFile, error) {
	return library.SourceFile{Suffix: "flac", BitRate: 900, Version: "v1"}, nil
}

func (l specLibrary) GetAlbum(_ context.Context, id string) (core.Album, error) {
	return core.Album{ID: id, Name: "Fierce", Artist: "Beyoncé", ArtistID: "ar1", Year: 2008, Tracks: []core.Track{l.tracks[0].Track}}, nil
}

func (specLibrary) GetArtist(_ context.Context, id string) (core.Artist, error) {
	return core.Artist{ID: id, Name: "Beyoncé", Albums: []core.Album{{ID: "al1", Name: "Fierce"}}}, nil
}

// specSource is followSource with similar artists and their top songs.
type specSource struct{ *followSource }

func (specSource) Search(_ context.Context, q string, _ core.EntityType) ([]core.ExternalResult, error) {
	return []core.ExternalResult{{Source: "deezer", ExternalID: "1", Title: q, Artist: q, Type: core.EntityArtist}}, nil
}

func (specSource) SimilarArtists(context.Context, string, int) ([]core.ExternalArtist, error) {
	return []core.ExternalArtist{{Source: "deezer", ExternalID: "2", Name: "Alice Cooper"}, {Source: "deezer", ExternalID: "3", Name: "Rihanna", CoverURL: "https://x/3.jpg"}}, nil
}

func (specSource) ArtistTopTracks(_ context.Context, id string, _ int) ([]core.ExternalResult, error) {
	return []core.ExternalResult{{Source: "deezer", ExternalID: "t" + id, Title: "Top " + id, Artist: "Rihanna", Album: "Loud", DurationMs: 200_000, CoverURL: "https://x/t.jpg", Type: core.EntityTrack}}, nil
}

// specPlaylists gives playlists the way Spotify's adapter does.
type specPlaylists struct{ oneSource }

func (specPlaylists) GetPlaylist(_ context.Context, id string) (core.ExternalPlaylist, error) {
	return core.ExternalPlaylist{Source: "spotify", ExternalID: id, Name: "Upstream", Tracks: []core.ExternalResult{
		{Source: "spotify", ExternalID: "up1", Title: "Up", Artist: "A", ArtistExternalID: "ar", AlbumExternalID: "al", Type: core.EntityTrack},
	}}, nil
}

type specEnv struct {
	srv    *Server
	st     *store.Store
	bus    *events.Bus
	tokens map[string]string // by the name used in specCall.as
	vars   map[string]string
}

// newSpecEnv is a server with every service wired in: real ones on a real
// database, and the fakes of the other tests for the outside world.
func newSpecEnv(t *testing.T) *specEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(t.TempDir() + "/spec.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	e := &specEnv{st: st, bus: events.New(), tokens: map[string]string{}, vars: map[string]string{"now": fmt.Sprint(time.Now().Unix() - 60)}}
	authSvc, tok := seededAuthToken(t, st)
	e.tokens[""] = tok
	users, err := authSvc.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.vars["ownerID"] = users[0].ID
	if e.vars["bobID"], err = authSvc.CreateUser(ctx, "bob", "pw123456", "role-requester"); err != nil {
		t.Fatal(err)
	}
	if e.tokens["bob"], err = authSvc.CreateSession(ctx, e.vars["bobID"]); err != nil {
		t.Fatal(err)
	}

	gain := -7.5
	halo := core.Track{ID: "t1", Title: "Halo", Artist: "Beyoncé", ArtistID: "ar1", Album: "Fierce", AlbumID: "al1", CoverArtID: "c1", DurationMs: 261_000, ReplayGain: &core.ReplayGain{TrackGain: &gain}}
	lib := specLibrary{&indexedLibrary{fakeLibrary: &fakeLibrary{}, tracks: []library.IndexedTrack{
		{Track: halo, Year: 2008, Genres: []string{"Pop"}},
		{Track: core.Track{ID: "t2", Title: "Halo of Flies", Artist: "Alice Cooper", ArtistID: "ar2", Album: "Killer", AlbumID: "al2"}, Year: 1971, Genres: []string{"Rock", "Pop"}},
	}}}
	src := specSource{&followSource{}}
	live := func() (library.LibraryAdapter, []search.SearchSource) { return lib, []search.SearchSource{src} }
	idx := libindex.New(st.DB(), live, time.Now, libindex.Options{Pace: time.Nanosecond})
	if err := idx.Run(ctx); err != nil {
		t.Fatal(err)
	}

	id := uuid.NewString
	cat := catalog.NewService(st.Q(), time.Now, id)
	tasteSvc := taste.NewService(st.Q(), cat, time.Now, id)
	likesSvc := likes.New(likes.Deps{DB: st.DB(), Catalog: cat, Taste: tasteSvc, Bus: e.bus, Now: time.Now, NewID: id})
	tasteSvc.SetLikes(likesSvc)
	eng := engine.New(st.Q(), tasteSvc, idx, func() []search.ArtistTopTracksProvider { return []search.ArtistTopTracksProvider{src} }, time.Now, nil, engine.DefaultOptions)
	followSvc := follow.New(st.DB(), live, nil, time.Now, follow.Options{Pace: time.Nanosecond})
	notes := notification.NewService(st.Q(), time.Now)
	if _, err := notes.Create(ctx, core.Notification{UserID: e.vars["bobID"], Type: "request.denied", Title: "Denied"}); err != nil {
		t.Fatal(err)
	}

	mgr := newFakeManager()
	mgr.jobs["done"] = core.DownloadJob{ID: "done", DedupKey: "k", Status: core.DownloadCompleted, Source: "deezer", ExternalID: "8", Title: "Halo", Artist: "Beyoncé", LibraryTrackID: "t1", Progress: 100}
	mgr.jobs["over"] = core.DownloadJob{ID: "over", Status: core.DownloadFailed, Error: "gone", Progress: -1}

	var runs atomic.Int32
	tc, err := transcode.New(transcode.Options{Dir: t.TempDir(), MaxBytes: 1 << 30, Encode: fakeEncoder(&runs)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tc.Close)
	clip := t.TempDir() + "/clip.mp3"
	if err := os.WriteFile(clip, []byte("clip"), 0o600); err != nil {
		t.Fatal(err)
	}
	searchReg := registry.NewRegistry("search")
	searchReg.Register("fake", func() registry.Plugin { return &fakeAdapter{typ: "search", name: "fake"} })

	owned := &core.MatchResult{Status: core.MatchInLibrary, LibraryTrackID: "t1", Method: core.MatchISRC, Confidence: 1}
	skeleton := core.DiscographyAlbum{Source: "deezer", ExternalID: "al1", Name: "Fierce", Year: 2008, Kind: "album", TotalTracks: 2}
	e.srv = NewServer(Deps{
		Auth: authSvc, Adapters: st.Q(), Events: e.bus, DataDir: t.TempDir(), Version: "test", PlaylistOwner: st.Q(),
		Search: searchReg, Downloader: registry.NewRegistry("downloader"), Lib: registry.NewRegistry("library"),
		Library: lib, LibIndex: idx, Transcode: tc, Downloads: mgr,
		SearchAggregator: fakeAgg{envs: []search.Envelope{
			{Source: "deezer", Status: search.StatusOK, Results: []core.ExternalResult{
				{Source: "deezer", ExternalID: "1", Title: "Halo", Artist: "Beyoncé", Type: core.EntityTrack, Match: owned},
				{Source: "deezer", ExternalID: "2", Title: "Other", Type: core.EntityTrack},
			}},
			{Source: "spotify", Status: search.StatusTimeout, Results: []core.ExternalResult{}},
			{Source: "spotify", Status: search.StatusError, Results: []core.ExternalResult{}, Error: "down"},
		}},
		Coverage: &fakeCoverage{
			artist:  core.ArtistDetail{Source: "deezer", ID: "1", Name: "Beyoncé", Resolved: true, Albums: []core.DiscographyAlbum{skeleton}, LibraryAlbums: []core.DiscographyAlbum{}},
			profile: core.ExternalArtist{Source: "deezer", ExternalID: "1", Name: "Beyoncé"},
			album: core.AlbumDetail{Source: "deezer", ID: "al1", Name: "Fierce", Artist: "Beyoncé", Tracks: []core.AlbumDetailTrack{
				{Title: "Halo", State: core.CoverageFull, LibraryTrack: &halo}, {Title: "Ego", State: core.CoverageNone},
			}},
			covs:        []core.AlbumCoverage{{Source: "deezer", ExternalAlbumID: "al1", State: core.CoveragePartial, OwnedCount: 1, TotalCount: 2, MissingTracks: []core.ExternalTrackRef{{Source: "deezer", ExternalID: "2", Title: "Ego"}}}},
			artistTotal: 2,
			discographies: []collectionFakeDiscography{{libraryArtistID: "ar1", name: "Beyoncé", source: "deezer", externalArtistID: "1",
				albums: []core.DiscographyAlbum{skeleton}}},
		},
		Sync: playlistsync.NewService(specPlaylists{}, noMatch{}, mgr, wiring.NewSyncStore(st.Q()), nil,
			func() int64 { return time.Now().Unix() }, id, nil),
		Requests: request.NewService(st.Q(), e.bus, time.Now), Notifications: notes,
		Play: play.NewService(st.Q(), cat, time.Now, id), Stats: play.NewStats(st.Q()),
		Scrobble: scrobble.NewService(st.Q(), &fakeScrobbler{authURL: "https://last.fm/x", authToken: "tok", completeSessionKey: "k", completeUsername: "me"}, cfgConfigured, time.Now, id),
		Lyrics:   &fakeLyrics{ok: true, res: lyrics.Lyrics{Synced: true, Lines: []lyrics.Line{{TimeMs: 1000, Text: "Hi"}}}},
		Voice:    &fakeVoiceSvc{name: "kokoro", clips: map[string]string{"0123456789abcdef0123456789abcdef": clip}},
		LLM:      &fakeLLMSvc{name: "", out: ""}, DJCatalog: dj.NewLibraryCatalog(st.Q()),
		Analysis: analysis.NewService(st.Q(), nil, time.Now),
		Taste:    tasteSvc, Likes: likesSvc, Engine: eng, Follow: followSvc,
		Mixes:    mixes.New(st.Q(), eng, tasteSvc, idx, time.Now, id),
		Discover: discover.New(st.Q(), eng, discover.Options{Remove: func(string) error { return nil }}, time.Now, id),
		Playback: playback.NewHub(nil, nil, nil),
		Discord:  &fakeDiscordBot{}, DiscordLinks: discord.NewLinks(kv{st}, time.Now),
	})
	seedLink(t, st, users[0].ID)
	return e
}

func (e *specEnv) fill(s string) string {
	return regexp.MustCompile(`\$\w+`).ReplaceAllStringFunc(s, func(name string) string {
		if v, ok := e.vars[name[1:]]; ok {
			return v
		}
		return name
	})
}

// field reads "a.0.b" out of decoded JSON.
func field(v any, path string) string {
	for _, part := range strings.Split(path, ".") {
		switch at := v.(type) {
		case object:
			v = at[part]
		case []any:
			var i int
			if _, err := fmt.Sscan(part, &i); err != nil || i >= len(at) {
				return ""
			}
			v = at[i]
		}
	}
	s, _ := v.(string)
	return s
}

// Real handlers answer what the spec says, for every operation not listed in
// specUncovered. The bodies sent are checked too, so the spec can't ask for
// less than the handlers need or forbid what they take.
func TestSpecMatchesHandlers(t *testing.T) {
	spec := loadSpec(t)
	e := newSpecEnv(t)

	covered := map[string]bool{}
	for _, c := range specCalls {
		op := spec.ops[c.op]
		if op == nil {
			t.Errorf("no operation %s", c.op)
			continue
		}
		path, body, ctype := e.fill(c.path), e.fill(c.body), "application/json"
		if plain, _, _ := strings.Cut(path, "?"); !op.match(plain) {
			t.Errorf("%s: %s is not %s", c.op, path, op.path)
			continue
		}
		if strings.Contains(path+body, "$") {
			t.Errorf("%s: something is missing in %s %s", c.op, path, body)
			continue
		}
		if body == "cover" {
			body, ctype = coverUpload()
		} else if body != "" {
			media, _ := dig(op.raw, "requestBody", "content", "application/json").(object)
			if media == nil {
				t.Errorf("%s: the spec has no JSON body", c.op)
			} else {
				for _, problem := range spec.checkJSON(media["schema"], []byte(body)) {
					t.Errorf("%s: the body sent: %s", c.op, problem)
				}
			}
		}
		if c.op == "listFollowedReleases" {
			if err := e.srv.deps.Follow.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
		}

		req := httptest.NewRequest(op.method, strings.ReplaceAll(apiPrefix+path, "é", "%C3%A9"), strings.NewReader(body))
		req.Header.Set("Content-Type", ctype)
		if tok, ok := e.tokens[c.as]; ok {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		for name := range req.URL.Query() {
			if !slices.ContainsFunc(op.params, func(p map[string]any) bool { return p["in"] == "query" && p["name"] == name }) {
				t.Errorf("%s: query parameter %s is not in the spec", c.op, name)
			}
		}
		rec := httptest.NewRecorder()
		e.srv.Handler().ServeHTTP(rec, req)
		want := c.want
		if want == 0 {
			want = http.StatusOK
		}
		if rec.Code != want {
			t.Errorf("%s %s = %d %.300s, want %d", c.op, path, rec.Code, rec.Body, want)
			continue
		}
		covered[c.op] = true
		for _, problem := range spec.checkResponse(t, op, rec.Code, rec.Header(), rec.Body.Bytes()) {
			t.Errorf("%s %s: %s", c.op, path, problem)
		}
		if name, from, ok := strings.Cut(c.keep, "="); ok {
			var v any
			if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
				t.Fatal(err)
			}
			if e.vars[name] = field(v, from); e.vars[name] == "" {
				t.Errorf("%s: no %s in %s", c.op, from, rec.Body)
			}
			if name == "sue" {
				e.tokens[name] = e.vars[name]
			}
		}
	}

	// A first run needs a server of its own.
	setup := send(newTestServer(t), http.MethodPost, "/api/v1/setup/admin", `{"username":"owner","password":"pw123456","device":{"name":"Phone"}}`, nil)
	for _, problem := range spec.checkResponse(t, spec.ops["createOwner"], setup.Code, setup.Header(), setup.Body.Bytes()) {
		t.Errorf("createOwner: %s", problem)
	}
	covered["createOwner"] = setup.Code == http.StatusOK

	for _, op := range spec.sortedOps() {
		if _, listed := specUncovered[op.id]; !covered[op.id] && !listed {
			t.Errorf("%s is not checked. Add a call to specCalls, or a reason to specUncovered.", op.id)
		}
	}
	for id := range specUncovered {
		if spec.ops[id] == nil {
			t.Errorf("specUncovered lists %s, which is not in the spec", id)
		}
	}
}

func dig(v object, path ...string) any {
	var at any = v
	for _, p := range path {
		m, _ := at.(object)
		at = m[p]
	}
	return at
}

// What travels over /ws matches the schemas the spec names for each type.
func TestSpecMatchesSocketMessages(t *testing.T) {
	spec := loadSpec(t)
	server, client := socketMessages(t, spec)
	e := newSpecEnv(t)
	hs := httptest.NewServer(e.srv.Handler())
	t.Cleanup(hs.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	device := func(id string) *websocket.Conn {
		return dialDevice(t, ctx, hs, e.tokens[""], id)
	}
	phone, desk := device("phone"), device("desk")
	seen := map[string]bool{}
	frame := func(c *websocket.Conn, want string) {
		t.Helper()
		readUntil(t, ctx, c, func(f wsFrame) bool {
			schema, known := server[f.Type]
			if !known {
				t.Errorf("%s is not in the spec", f.Type)
				return false
			}
			for _, problem := range spec.checkJSON(schema, f.Payload) {
				t.Errorf("%s: %s", f.Type, problem)
			}
			seen[f.Type] = true
			return f.Type == want
		})
	}
	say := func(c *websocket.Conn, typ, payload string) {
		t.Helper()
		for _, problem := range spec.checkJSON(client[typ], []byte(payload)) {
			t.Errorf("sent %s: %s", typ, problem)
		}
		if err := wsjson.Write(ctx, c, map[string]any{"type": typ, "payload": json.RawMessage(payload)}); err != nil {
			t.Fatal(err)
		}
	}
	playing, err := json.Marshal(playback.State{
		Queue:   []playback.Track{{Track: core.Track{ID: "t1", Title: "Halo", Artist: "Beyoncé"}}},
		Playing: true, PositionMs: 1000, Volume: 0.5, Repeat: "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	state := string(playing)

	// The playback protocol.
	frame(phone, playback.MsgSession)
	frame(desk, playback.MsgSession)
	say(phone, playback.MsgHello, `{"id":"phone","name":"Phone","kind":"phone","features":["queueBatch"]}`)
	say(phone, playback.MsgState, state)
	say(phone, playback.MsgClaim, state)
	frame(phone, playback.MsgSession)
	for { // until desk sees who plays
		var f wsFrame
		if err := wsjson.Read(ctx, desk, &f); err != nil {
			t.Fatal(err)
		}
		var s playback.Session
		if err := json.Unmarshal(f.Payload, &s); err == nil && s.ActiveDeviceID == "phone" {
			break
		}
	}
	say(desk, playback.MsgCommand, `{"action":"seek","positionMs":5000}`)
	frame(phone, playback.MsgCommand)
	say(desk, playback.MsgTransfer, `{"deviceId":"desk","play":true}`)
	frame(phone, playback.MsgDeactivate)
	frame(desk, playback.MsgActivate)

	// The bus. Those with a service behind them come from it.
	if rec := do(t, e.srv, &http.Cookie{Name: sessionCookie, Value: e.tokens[""]}, http.MethodPut, "/api/v1/likes", `{"kind":"track",`+jsonTrack+`}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	frame(desk, likes.TopicChanged)
	if rec := do(t, e.srv, &http.Cookie{Name: sessionCookie, Value: e.tokens[""]}, http.MethodPost, "/api/v1/playlists", `{"name":"P"}`); rec.Code != 201 {
		t.Fatal(rec.Body)
	}
	frame(desk, playlistshare.TopicChanged)
	if rec := send(e.srv, http.MethodPost, "/api/v1/requests", `{"source":"deezer","externalId":"1",`+jsonTrack+`}`, withBearer(e.tokens["bob"])); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	frame(desk, request.TopicCreated)

	job := core.DownloadEvent{JobID: "j", DedupKey: "k", Status: core.DownloadRunning, Progress: -1, Source: "deezer", ExternalID: "1"}
	full := job
	full.Status, full.Error, full.LibraryTrackID, full.CoverArtID, full.CanonicalID = core.DownloadFailed, "no", "t1", "c1", "cid"
	for _, ev := range []events.Event{
		{Topic: download.TopicQueued, Payload: job}, {Topic: download.TopicProgress, Payload: job},
		{Topic: download.TopicComplete, Payload: full}, {Topic: download.TopicFailed, Payload: full},
		{Topic: download.TopicLibraryUpdate, Payload: core.LibraryUpdatedEvent{}},
		{Topic: download.TopicQueueState, Payload: core.QueueStateEvent{Paused: true}},
		{Topic: download.TopicRemoved, Payload: core.DownloadRemovedEvent{JobIDs: []string{"j"}}},
		{Topic: libindex.TopicIndexed, Payload: struct{}{}},
		{Topic: request.TopicUpdated, Payload: core.RequestEvent{Request: core.Request{ID: "r", RequestedBy: e.vars["ownerID"], Status: "denied"}, TargetUserID: e.vars["ownerID"]}},
		{Topic: request.TopicCanceled, Payload: core.RequestEvent{Request: core.Request{ID: "r", RequestedBy: e.vars["ownerID"], Status: "pending"}}},
		notification.NewEvent(core.Notification{ID: "n", UserID: e.vars["ownerID"], Type: "request.approved", Title: "T", CreatedAt: 1}),
	} {
		e.bus.Publish(ev)
		frame(desk, ev.Topic)
	}

	missing := maps.Clone(server)
	for typ := range seen {
		delete(missing, typ)
	}
	if len(missing) > 0 {
		t.Errorf("not checked: %v", slices.Collect(maps.Keys(missing)))
	}
}
