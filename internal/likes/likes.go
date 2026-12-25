// Package likes keeps each user's Liked Songs. A like is stored against the
// song's catalog entity, so it outlives the library ids it was made with; the
// list is served with current library data wherever the library index has it.
package likes

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/resolver"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// MaxPerRequest caps how many songs one call can like.
const MaxPerRequest = 1000

// maxResolvePerList bounds how many songs one listing looks up again, since
// each can cost a library search. The rest are picked up by later listings.
const maxResolvePerList = 25

// ErrInvalid is returned for a song without an id or title.
var ErrInvalid = errors.New("likes: a song needs an id and a title")

// Querier is the store surface the service needs.
type Querier interface {
	UpsertLike(ctx context.Context, arg db.UpsertLikeParams) error
	DeleteLike(ctx context.Context, arg db.DeleteLikeParams) (int64, error)
	UpdateLikeLibraryID(ctx context.Context, arg db.UpdateLikeLibraryIDParams) error
	ListLikes(ctx context.Context, userID string) ([]db.ListLikesRow, error)
	CountLibraryTracks(ctx context.Context) (int64, error)
}

// CanonicalMinter mints catalog IDs. *catalog.Service satisfies it.
type CanonicalMinter interface {
	CanonicalFor(ctx context.Context, id catalog.Identity) (string, error)
}

// Resolver finds a catalog entity in the current library.
type Resolver interface {
	Resolve(ctx context.Context, catalogID string) (resolver.Addressing, error)
}

// Taste is told about changes: a like feeds recommendations and takes back an
// earlier thumbs-down on the same song.
type Taste interface {
	ClearFeedback(ctx context.Context, userID, kind, key string) error
	Invalidate(userID string)
}

// Track is a liked song.
type Track struct {
	core.Track
	// CatalogID is the song's stable id. Some lists (top songs, history) play
	// songs by it, so clients match likes on either id.
	CatalogID string `json:"catalogId"`
	LikedAt   int64  `json:"likedAt"` // unix seconds
	// Missing marks a song that is no longer in the library.
	Missing bool `json:"missing,omitempty"`
}

// Service stores and lists likes.
type Service struct {
	q     Querier
	cat   CanonicalMinter
	res   Resolver
	taste Taste
	now   func() time.Time
}

// NewService builds the service. res and taste may be nil.
func NewService(q Querier, cat CanonicalMinter, res Resolver, taste Taste, now func() time.Time) *Service {
	return &Service{q: q, cat: cat, res: res, taste: taste, now: now}
}

// Like adds songs to the user's Liked Songs. The first song given ends up at
// the top of the list, as when liking a whole album.
func (s *Service) Like(ctx context.Context, userID string, tracks []core.Track) error {
	if len(tracks) == 0 || len(tracks) > MaxPerRequest {
		return ErrInvalid
	}
	for i, t := range tracks {
		if strings.HasPrefix(t.ID, "trk_") && s.res != nil {
			// Played by catalog id: store where the library has it.
			if addr, err := s.res.Resolve(ctx, t.ID); err == nil && addr.Found {
				tracks[i].ID = addr.BackendID
			}
		}
		if t.ID == "" || strings.TrimSpace(t.Title) == "" {
			return ErrInvalid
		}
	}
	if s.taste != nil {
		defer s.taste.Invalidate(userID)
	}
	now := s.now().Unix()
	for i := len(tracks) - 1; i >= 0; i-- {
		t := tracks[i]
		// Metadata only, exactly like play.Record, so a like lands on the same
		// catalog entity as the song's plays.
		cid, err := s.cat.CanonicalFor(ctx, catalog.Identity{
			Kind: "track", Title: t.Title, Artist: t.Artist, Album: t.Album, ISRC: t.ISRC, DurationMs: t.DurationMs,
		})
		if err != nil {
			return err
		}
		snap, err := json.Marshal(t)
		if err != nil {
			return err
		}
		if err := s.q.UpsertLike(ctx, db.UpsertLikeParams{
			UserID: userID, CatalogID: cid, LibraryTrackID: t.ID, Track: string(snap), LikedAt: now,
		}); err != nil {
			return err
		}
		if s.taste != nil {
			if err := s.taste.ClearFeedback(ctx, userID, "track", cid); err != nil {
				return err
			}
		}
	}
	return nil
}

// Unlike removes a song by its library or catalog id. Removing one that isn't liked is a
// no-op.
func (s *Service) Unlike(ctx context.Context, userID, id string) error {
	n, err := s.q.DeleteLike(ctx, db.DeleteLikeParams{UserID: userID, ID: id})
	if err == nil && n > 0 && s.taste != nil {
		s.taste.Invalidate(userID)
	}
	return err
}

// List returns the user's Liked Songs, newest first. Songs whose library id
// changed are found again and their new id is kept.
func (s *Service) List(ctx context.Context, userID string) ([]Track, error) {
	rows, err := s.q.ListLikes(ctx, userID)
	if err != nil {
		return nil, err
	}
	// Until the library has been indexed, nothing can be called missing.
	indexed := false
	if n, err := s.q.CountLibraryTracks(ctx); err == nil {
		indexed = n > 0
	}
	out := make([]Track, 0, len(rows))
	resolved := 0
	for _, r := range rows {
		t := Track{CatalogID: r.CatalogID, LikedAt: r.LikedAt}
		if r.InIndex != 0 {
			t.Track = core.Track{
				ID: r.LibraryTrackID, Title: r.Title, Artist: r.Artist, ArtistID: r.ArtistID,
				Album: r.Album, AlbumID: r.AlbumID, CoverArtID: r.CoverArtID,
				TrackNumber: int(r.TrackNumber), DiscNumber: int(r.DiscNumber), DurationMs: int(r.DurationMs),
				BitRate: int(r.BitRate), Suffix: r.Suffix, ContentType: r.ContentType, ISRC: r.Isrc,
			}
			out = append(out, t)
			continue
		}
		if err := json.Unmarshal([]byte(r.Track), &t.Track); err != nil {
			log.Printf("likes: unreadable snapshot for %s: %v", r.CatalogID, err)
		}
		t.ID = r.LibraryTrackID
		if indexed && s.res != nil && resolved < maxResolvePerList {
			resolved++
			switch addr, err := s.res.Resolve(ctx, r.CatalogID); {
			case err != nil: // the library didn't answer: keep what we have
			case !addr.Found:
				t.Missing = true
			case addr.BackendID != r.LibraryTrackID:
				t.ID = addr.BackendID
				if addr.CoverArtID != "" {
					t.CoverArtID = addr.CoverArtID
				}
				if err := s.q.UpdateLikeLibraryID(ctx, db.UpdateLikeLibraryIDParams{
					LibraryTrackID: addr.BackendID, UserID: userID, CatalogID: r.CatalogID,
				}); err != nil {
					return nil, err
				}
			}
		}
		out = append(out, t)
	}
	return out, nil
}
