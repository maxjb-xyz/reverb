// Package play records user play events and mints catalog IDs for each track.
package play

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/report"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// PlayInput carries the metadata and timing for a single play event.
type PlayInput struct {
	LibraryTrackID string
	Title          string
	Artist         string
	Album          string
	ISRC           string
	DurationMs     int
	MsPlayed       int
	Completed      bool
	PlayedAt       int64 // unix seconds; 0 means "use now"
	// ClientID is the client's own id for this play. Optional; it makes sending
	// the play again safe (see RecordPlayWith).
	ClientID string
}

// ErrInvalid is returned for a play that can never be stored as sent.
var ErrInvalid = errors.New("play: invalid input")

// Querier is the narrow persistence slice play needs. *db.Queries satisfies it.
type Querier interface {
	InTx(ctx context.Context, fn func(*db.Queries) error) error
	GetClientReceipt(ctx context.Context, arg db.GetClientReceiptParams) (string, error)
	UpdatePlayProgress(ctx context.Context, arg db.UpdatePlayProgressParams) error
	DeletePlay(ctx context.Context, arg db.DeletePlayParams) error
	CountPlaysByCatalog(ctx context.Context, arg db.CountPlaysByCatalogParams) (int64, error)
}

// CanonicalMinter resolves or mints a catalog ID for an identity, and resolves
// (lookup-only, no minting) an identity to an existing catalog ID.
// *catalog.Service satisfies this interface.
type CanonicalMinter interface {
	CanonicalFor(ctx context.Context, id catalog.Identity) (string, error)
	Lookup(ctx context.Context, id catalog.Identity) (catalogID string, found bool, err error)
}

// Service records user play events.
type Service struct {
	q     Querier
	cat   CanonicalMinter
	now   func() time.Time
	idgen func() string
}

// NewService constructs a Service.
func NewService(q Querier, cat CanonicalMinter, now func() time.Time, idgen func() string) *Service {
	return &Service{q: q, cat: cat, now: now, idgen: idgen}
}

// Record mints a catalog ID for the given track and inserts a play row scoped
// to userID. Source and ExternalID are intentionally left empty: the FE Track
// has no track-level external id, so these are pure-library entities.
func (s *Service) Record(ctx context.Context, userID string, in PlayInput) error {
	_, err := s.RecordPlay(ctx, userID, in)
	return err
}

// RecordPlay is Record that also returns the new play's id, so the caller can
// later report the final listened time with UpdateProgress.
func (s *Service) RecordPlay(ctx context.Context, userID string, in PlayInput) (string, error) {
	id, _, err := s.RecordPlayWith(ctx, userID, in, nil)
	return id, err
}

// RecordPlayWith is RecordPlay that also runs with() in the same transaction as
// the insert, so the play and whatever with() writes are both stored or neither
// is. with() receives the play as stored: PlayedAt is always set.
//
// With in.ClientID set the call is safe to repeat, also concurrently: the first
// one stores the play and runs with(); later ones return the same id with
// repeat = true. A repeat's only effect is to raise the listened time and the
// completed flag, exactly like UpdateProgress, so a client may send a play again
// once it knows how it ended. The id belongs to userID: another user's identical
// id is a different play. Bad input gives an error wrapping ErrInvalid.
func (s *Service) RecordPlayWith(
	ctx context.Context, userID string, in PlayInput, with func(q *db.Queries, in PlayInput) error,
) (id string, repeat bool, err error) {
	now := s.now()
	if in.ClientID != "" {
		if in, err = check(in, now); err != nil {
			return "", false, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		// The usual repeat: answer without touching the catalog.
		ref, err := s.q.GetClientReceipt(ctx, receiptKey(userID, in.ClientID))
		if err == nil {
			return ref, true, s.UpdateProgress(ctx, userID, ref, in.MsPlayed, in.Completed)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", false, err
		}
	}
	if in.PlayedAt == 0 {
		in.PlayedAt = now.Unix()
	}

	cid, err := s.cat.CanonicalFor(ctx, catalog.Identity{
		Kind:       "track",
		Title:      in.Title,
		Artist:     in.Artist,
		Album:      in.Album,
		ISRC:       in.ISRC,
		DurationMs: in.DurationMs,
		// Source and ExternalID intentionally empty.
	})
	if err != nil {
		return "", false, err
	}

	completed := int64(0)
	if in.Completed {
		completed = 1
	}

	id = s.idgen()
	err = s.q.InTx(ctx, func(q *db.Queries) error {
		if in.ClientID != "" {
			n, err := q.InsertClientReceipt(ctx, db.InsertClientReceiptParams{
				UserID: userID, Kind: report.KindPlay, ClientID: in.ClientID, RefID: id, CreatedAt: now.Unix(),
			})
			if err != nil {
				return err
			}
			if n == 0 { // a concurrent request got there first
				repeat = true
				return nil
			}
		}
		if err := q.InsertPlay(ctx, db.InsertPlayParams{
			ID:        id,
			UserID:    userID,
			CatalogID: cid,
			PlayedAt:  in.PlayedAt,
			MsPlayed:  int64(in.MsPlayed),
			Completed: completed,
			CreatedAt: now.Unix(),
		}); err != nil {
			return err
		}
		if with != nil {
			return with(q, in)
		}
		return nil
	})
	if err != nil {
		return "", false, err
	}
	if repeat {
		ref, err := s.q.GetClientReceipt(ctx, receiptKey(userID, in.ClientID))
		if err != nil {
			return "", false, err
		}
		return ref, true, s.UpdateProgress(ctx, userID, ref, in.MsPlayed, in.Completed)
	}
	return id, false, nil
}

func receiptKey(userID, clientID string) db.GetClientReceiptParams {
	return db.GetClientReceiptParams{UserID: userID, Kind: report.KindPlay, ClientID: clientID}
}

// check validates a play that carries a client id and settles its time.
func check(in PlayInput, now time.Time) (PlayInput, error) {
	if !report.ValidID(in.ClientID) {
		return in, errors.New("bad client id")
	}
	if strings.TrimSpace(in.Title) == "" {
		return in, errors.New("title is required")
	}
	if err := report.CheckText(in.LibraryTrackID, in.Title, in.Artist, in.Album, in.ISRC); err != nil {
		return in, err
	}
	if err := report.CheckMs(in.DurationMs); err != nil {
		return in, err
	}
	if err := report.CheckMs(in.MsPlayed); err != nil {
		return in, err
	}
	if in.PlayedAt == 0 {
		return in, nil // now
	}
	at, err := report.CheckTime(in.PlayedAt, now)
	in.PlayedAt = at
	return in, err
}

// UpdateProgress records the final listened time of a play owned by userID.
// A play is recorded as soon as it qualifies (half the song or four minutes),
// so without this every play would count only the time heard up to that point.
// Values only ever go up, so a late or repeated update cannot shrink a play,
// and the query is owner-scoped like Delete: another user's id is a no-op.
func (s *Service) UpdateProgress(ctx context.Context, userID, playID string, msPlayed int, completed bool) error {
	if msPlayed < 0 {
		msPlayed = 0
	}
	c := int64(0)
	if completed {
		c = 1
	}
	return s.q.UpdatePlayProgress(ctx, db.UpdatePlayProgressParams{
		MsPlayed:  int64(msPlayed),
		Completed: c,
		ID:        playID,
		UserID:    userID,
	})
}

// PlayCountQuery is a single track identity for which the caller wants a play
// count. Key is an opaque caller-supplied handle echoed back in the result map.
type PlayCountQuery struct {
	Key        string
	Title      string
	Artist     string
	Album      string
	ISRC       string
	DurationMs int
}

// PlayCounts returns the all-time play count for each requested track identity,
// scoped to userID. For each item it resolves the canonical catalog id via a
// LOOKUP-ONLY path (no minting): an identity that has never been recorded
// resolves to no entity and counts 0. The result maps each item's Key to its
// count. Identities build the SAME catalog.Identity that Record builds (Kind
// "track", Source/ExternalID empty), so a played track resolves to the same
// entity it was recorded under.
func (s *Service) PlayCounts(ctx context.Context, userID string, items []PlayCountQuery) (map[string]int, error) {
	out := make(map[string]int, len(items))
	for _, it := range items {
		cid, found, err := s.cat.Lookup(ctx, catalog.Identity{
			Kind:       "track",
			Title:      it.Title,
			Artist:     it.Artist,
			Album:      it.Album,
			ISRC:       it.ISRC,
			DurationMs: it.DurationMs,
			// Source and ExternalID intentionally empty, exactly like Record.
		})
		if err != nil {
			return nil, err
		}
		if !found {
			out[it.Key] = 0
			continue
		}
		n, err := s.q.CountPlaysByCatalog(ctx, db.CountPlaysByCatalogParams{
			UserID:    userID,
			CatalogID: cid,
		})
		if err != nil {
			return nil, err
		}
		out[it.Key] = int(n)
	}
	return out, nil
}

// Delete removes a single play owned by userID. Owner-scoping is enforced in the
// query (WHERE id = ? AND user_id = ?): a request for another user's play id
// matches zero rows and is a no-op — a user can NEVER delete another user's play.
func (s *Service) Delete(ctx context.Context, userID, playID string) error {
	return s.q.DeletePlay(ctx, db.DeletePlayParams{ID: playID, UserID: userID})
}
