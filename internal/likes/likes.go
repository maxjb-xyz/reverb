// Package likes keeps the tracks, albums and artists each user liked.
//
// A like is stored under a stable identity, not a library id, so it survives a
// library backend swap: a track under its catalog id, an album or artist under
// a key made from its names. The matching library item is worked out from the
// library index and kept up to date as the library changes, so something liked
// before it was downloaded becomes playable afterwards.
package likes

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/matching"
	"github.com/maxjb-xyz/reverb/internal/store/db"
	"github.com/maxjb-xyz/reverb/internal/taste"
)

// Kinds of things a user can like.
const (
	KindTrack  = taste.LikeTrack
	KindAlbum  = taste.LikeAlbum
	KindArtist = taste.LikeArtist
)

// TopicChanged is published after a user's likes changed.
const TopicChanged = "likes.changed"

// TombstoneTTL is how long a removed like stays in the change feed. A client
// away for longer starts over.
const TombstoneTTL = 90 * 24 * time.Hour

// ErrInvalid is returned for a like that names nothing.
var ErrInvalid = errors.New("invalid like")

// Ref names something to like. Library items give LibraryID; items from a
// search source give Source and ExternalID. Title is the artist's name when
// Kind is artist.
type Ref struct {
	Kind       string `json:"kind"`
	LibraryID  string `json:"libraryId,omitempty"`
	Source     string `json:"source,omitempty"`
	ExternalID string `json:"externalId,omitempty"`
	Title      string `json:"title"`
	Artist     string `json:"artist,omitempty"`
	Album      string `json:"album,omitempty"`
	ISRC       string `json:"isrc,omitempty"`
	DurationMs int    `json:"durationMs,omitempty"`
	CoverURL   string `json:"coverUrl,omitempty"`
}

// Like is one liked item. LibraryID, CoverArtID and Track are set while the
// item is in the library; Track only for tracks, once the library index has it.
type Like struct {
	Ref
	Key        string      `json:"key"`
	LikedAt    int64       `json:"likedAt"`
	CoverArtID string      `json:"coverArtId,omitempty"`
	Track      *core.Track `json:"track,omitempty"`
}

// Event is the payload of TopicChanged. Resync means the changes are not
// listed: the client should ask again.
type Event struct {
	TargetUserID string   `json:"-"`
	Resync       bool     `json:"resync"`
	Changes      []Change `json:"changes"`
}

// Change is one like that was added or removed.
type Change struct {
	Kind       string `json:"kind"`
	Key        string `json:"key"`
	Liked      bool   `json:"liked"`
	LibraryID  string `json:"libraryId,omitempty"`
	Source     string `json:"source,omitempty"`
	ExternalID string `json:"externalId,omitempty"`
}

// Index tells where the library index stands. *libindex.Service satisfies it.
type Index interface {
	Position(ctx context.Context) (generation string, seq int64, ok bool, err error)
}

// Catalog mints track identities. *catalog.Service satisfies it.
type Catalog interface {
	CanonicalFor(ctx context.Context, id catalog.Identity) (string, error)
}

// Taste is told when a user's likes changed. *taste.Service satisfies it.
type Taste interface {
	Invalidate(userID string)
}

// Publisher sends events to connected clients. *events.Bus satisfies it.
type Publisher interface {
	Publish(ev events.Event)
}

// Service stores and serves likes. Index, Taste and Bus may be nil.
type Service struct {
	sqldb *sql.DB
	q     *db.Queries
	cat   Catalog
	index Index
	taste Taste
	bus   Publisher
	now   func() time.Time
	idgen func() string
}

// Deps are what a Service is built from.
type Deps struct {
	DB      *sql.DB
	Catalog Catalog
	Index   Index
	Taste   Taste
	Bus     Publisher
	Now     func() time.Time
	NewID   func() string
}

// New constructs a Service over the app database.
func New(d Deps) *Service {
	return &Service{sqldb: d.DB, q: db.New(d.DB), cat: d.Catalog, index: d.Index, taste: d.Taste, bus: d.Bus, now: d.Now, idgen: d.NewID}
}

// ValidKind reports whether kind is something that can be liked.
func ValidKind(kind string) bool {
	return kind == KindTrack || kind == KindAlbum || kind == KindArtist
}

// normKey is a name's normalized form, or the name itself when nothing of it
// survives ("÷", "!!!").
func normKey(name string) string {
	if n := matching.Normalize(name); n != "" {
		return n
	}
	return "=" + strings.ToLower(strings.TrimSpace(name))
}

func hashKey(prefix string, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return prefix + hex.EncodeToString(sum[:12])
}

// artistKey is the key taste feedback also uses. Names it can't express get a
// hash of the name.
func artistKey(name string) string {
	if k := matching.ArtistKey(name); k != "" {
		return k
	}
	return hashKey("art_", normKey(name))
}

func albumKey(title, artist string) string {
	return hashKey("alb_", normKey(title), artistKey(artist))
}

// clean trims and checks a ref. An artist's name may come as Title or Artist.
func clean(r Ref) (Ref, error) {
	r.Title, r.Artist, r.Album = clip(r.Title, 300), clip(r.Artist, 300), clip(r.Album, 300)
	if r.Source == "library" {
		if r.LibraryID == "" {
			r.LibraryID = r.ExternalID
		}
		r.Source, r.ExternalID = "", ""
	}
	if r.Source == "" || r.ExternalID == "" {
		r.Source, r.ExternalID = "", ""
	}
	if r.Kind == KindArtist {
		if r.Title == "" {
			r.Title = r.Artist
		}
		r.Artist, r.Album, r.ISRC, r.DurationMs = r.Title, "", "", 0
	}
	if !strings.HasPrefix(r.CoverURL, "https://") && !strings.HasPrefix(r.CoverURL, "http://") || len(r.CoverURL) > 2000 {
		r.CoverURL = ""
	}
	r.DurationMs = max(r.DurationMs, 0)
	if !ValidKind(r.Kind) || r.Title == "" || len(r.LibraryID) > 200 || len(r.Source) > 50 || len(r.ExternalID) > 200 || len(r.ISRC) > 50 {
		return r, ErrInvalid
	}
	return r, nil
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return s
}

// Like stores a like and returns it. Liking something already liked changes
// nothing. A thumbs-down of the same track or artist is removed.
func (s *Service) Like(ctx context.Context, userID string, ref Ref) (Like, error) {
	ref, err := clean(ref)
	if err != nil {
		return Like{}, err
	}
	ready, err := s.reconcile(ctx, userID, false)
	if err != nil {
		return Like{}, err
	}
	if ready {
		if ref, err = s.locate(ctx, ref); err != nil {
			return Like{}, err
		}
	}
	key := ""
	switch ref.Kind {
	case KindTrack:
		key, err = s.cat.CanonicalFor(ctx, catalog.Identity{
			Kind: "track", Title: ref.Title, Artist: ref.Artist, Album: ref.Album, ISRC: ref.ISRC,
			DurationMs: ref.DurationMs, Source: ref.Source, ExternalID: ref.ExternalID,
		})
		if err != nil {
			return Like{}, err
		}
	case KindAlbum:
		key = albumKey(ref.Title, ref.Artist)
	case KindArtist:
		key = artistKey(ref.Title)
	}

	var row db.Like
	changed := false
	err = s.write(ctx, userID, func(q *db.Queries) error {
		old, found, err := existing(ctx, q, userID, ref.Kind, key, ref.LibraryID)
		if err != nil {
			return err
		}
		switch {
		case !found:
			seq, err := q.NextLikeSeq(ctx, userID)
			if err != nil {
				return err
			}
			row = db.Like{
				UserID: userID, Kind: ref.Kind, TargetKey: key, Title: ref.Title, Artist: ref.Artist,
				ArtistKey: matching.ArtistKey(ref.Artist), Album: ref.Album, DurationMs: int64(ref.DurationMs), Isrc: ref.ISRC,
				Source: ref.Source, ExternalID: ref.ExternalID, CoverUrl: ref.CoverURL, LibraryID: ref.LibraryID,
				LikedAtMs: s.now().UnixMilli(), Seq: seq,
			}
			if err := q.InsertLike(ctx, db.InsertLikeParams(row)); err != nil {
				return err
			}
			if err := q.DeleteLikeTombstone(ctx, db.DeleteLikeTombstoneParams{UserID: userID, Kind: ref.Kind, TargetKey: key}); err != nil {
				return err
			}
			changed = true
		case old.LibraryID == "" && ref.LibraryID != "":
			if err := setLibraryID(ctx, q, &old, ref.LibraryID); err != nil {
				return err
			}
			row, changed = old, true
		default:
			row = old
		}
		return clearFeedback(ctx, q, row)
	})
	if err != nil {
		return Like{}, err
	}
	s.invalidate(userID)
	if changed {
		s.publish(userID, change(row, true))
	}
	out, err := s.hydrate(ctx, []db.Like{row}, ready)
	if err != nil {
		return Like{}, err
	}
	return out[0], nil
}

// existing finds the user's like of an item: by its key, or because it is the
// same library item under another identity.
func existing(ctx context.Context, q *db.Queries, userID, kind, key, libraryID string) (db.Like, bool, error) {
	row, err := q.GetLike(ctx, db.GetLikeParams{UserID: userID, Kind: kind, TargetKey: key})
	if err == nil {
		return row, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return db.Like{}, false, err
	}
	if libraryID == "" {
		return db.Like{}, false, nil
	}
	rows, err := q.ListLikesByLibraryIDs(ctx, db.ListLikesByLibraryIDsParams{UserID: userID, Ids: []string{libraryID}})
	if err != nil {
		return db.Like{}, false, err
	}
	for _, r := range rows {
		if r.Kind == kind {
			return r, true, nil
		}
	}
	return db.Like{}, false, nil
}

func setLibraryID(ctx context.Context, q *db.Queries, l *db.Like, id string) error {
	seq, err := q.NextLikeSeq(ctx, l.UserID)
	if err != nil {
		return err
	}
	n, err := q.SetLikeLibraryID(ctx, db.SetLikeLibraryIDParams{
		LibraryID: id, Seq: seq, UserID: l.UserID, Kind: l.Kind, TargetKey: l.TargetKey, Was: l.LibraryID,
	})
	if err == nil && n > 0 {
		l.LibraryID, l.Seq = id, seq
	}
	return err
}

// clearFeedback removes the thumbs-down a like contradicts.
func clearFeedback(ctx context.Context, q *db.Queries, l db.Like) error {
	if l.Kind == KindAlbum {
		return nil
	}
	if err := q.DeleteTasteFeedback(ctx, db.DeleteTasteFeedbackParams{UserID: l.UserID, TargetKind: l.Kind, TargetKey: l.TargetKey}); err != nil {
		return err
	}
	if l.Kind != KindTrack || l.LibraryID == "" {
		return nil
	}
	// The same library track may have been thumbed down under another identity.
	// Its stored library id can be from an earlier backend, so the names must
	// agree too.
	rows, err := q.ListTasteFeedback(ctx, l.UserID)
	if err != nil {
		return err
	}
	for _, f := range rows {
		if f.TargetKind == taste.TargetTrack && f.LibraryID == l.LibraryID && sameSong(f.Label, f.Sublabel, l.Title, l.Artist) {
			if err := q.DeleteTasteFeedback(ctx, db.DeleteTasteFeedbackParams{UserID: l.UserID, TargetKind: f.TargetKind, TargetKey: f.TargetKey}); err != nil {
				return err
			}
		}
	}
	return nil
}

func sameSong(title1, artist1, title2, artist2 string) bool {
	return normKey(title1) == normKey(title2) && artistKey(artist1) == artistKey(artist2)
}

// Unlike removes a like by its key. libraryID, when given, also names the item:
// it finds a like whose key has changed since the client saw it. Removing
// something that isn't liked is a no-op.
func (s *Service) Unlike(ctx context.Context, userID, kind, key, libraryID string) error {
	if !ValidKind(kind) || key == "" {
		return ErrInvalid
	}
	var gone []db.Like
	err := s.write(ctx, userID, func(q *db.Queries) error {
		row, found, err := existing(ctx, q, userID, kind, key, libraryID)
		if err != nil || !found {
			return err
		}
		gone = []db.Like{row}
		if row.LibraryID != "" {
			// Two likes can turn out to be one library item. They go together,
			// or the item would still show as liked.
			rows, err := q.ListLikesByLibraryIDs(ctx, db.ListLikesByLibraryIDsParams{UserID: userID, Ids: []string{row.LibraryID}})
			if err != nil {
				return err
			}
			gone = slices.DeleteFunc(rows, func(l db.Like) bool { return l.Kind != kind })
		}
		now := s.now()
		for _, l := range gone {
			seq, err := q.NextLikeSeq(ctx, userID)
			if err != nil {
				return err
			}
			if err := q.DeleteLike(ctx, db.DeleteLikeParams{UserID: userID, Kind: l.Kind, TargetKey: l.TargetKey}); err != nil {
				return err
			}
			if err := q.UpsertLikeTombstone(ctx, db.UpsertLikeTombstoneParams{
				UserID: userID, Kind: l.Kind, TargetKey: l.TargetKey, Seq: seq, DeletedAt: now.Unix(),
			}); err != nil {
				return err
			}
		}
		return prune(ctx, q, userID, now.Add(-TombstoneTTL).Unix())
	})
	if err != nil || len(gone) == 0 {
		return err
	}
	s.invalidate(userID)
	changes := make([]Change, len(gone))
	for i, l := range gone {
		changes[i] = change(l, false)
	}
	s.publish(userID, changes...)
	return nil
}

// ClearDisliked removes the like that a new thumbs-down contradicts.
func (s *Service) ClearDisliked(ctx context.Context, userID, kind, key, libraryID string) error {
	return s.Unlike(ctx, userID, kind, key, libraryID)
}

func prune(ctx context.Context, q *db.Queries, userID string, before int64) error {
	expired, err := q.MaxLikeTombstoneSeqBefore(ctx, db.MaxLikeTombstoneSeqBeforeParams{UserID: userID, DeletedAt: before})
	if err != nil || expired == 0 {
		return err
	}
	if err := q.DeleteLikeTombstonesThrough(ctx, db.DeleteLikeTombstonesThroughParams{UserID: userID, Seq: expired}); err != nil {
		return err
	}
	return q.SetLikePrunedSeq(ctx, db.SetLikePrunedSeqParams{PrunedSeq: expired, UserID: userID})
}

// write runs fn in a transaction that holds the write lock from the start.
func (s *Service) write(ctx context.Context, userID string, fn func(q *db.Queries) error) error {
	tx, err := s.sqldb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.EnsureLikeState(ctx, db.EnsureLikeStateParams{UserID: userID, Generation: s.idgen()}); err != nil {
		return err
	}
	if err := fn(q); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) invalidate(userID string) {
	if s.taste != nil {
		s.taste.Invalidate(userID)
	}
}

func change(l db.Like, liked bool) Change {
	return Change{Kind: l.Kind, Key: l.TargetKey, Liked: liked, LibraryID: l.LibraryID, Source: l.Source, ExternalID: l.ExternalID}
}

// publish reports changes to the user's own connections. No changes means
// "ask again".
func (s *Service) publish(userID string, changes ...Change) {
	if s.bus == nil {
		return
	}
	ev := Event{TargetUserID: userID, Changes: changes}
	if len(changes) == 0 {
		ev.Resync, ev.Changes = true, []Change{}
	}
	s.bus.Publish(events.Event{Topic: TopicChanged, Payload: ev})
}
