// Package playlistshare decides who may see and change a playlist, and tells
// connected people when one they can see has changed.
//
// A playlist has one owner. It can be shared with everyone on the server, who
// may then play and copy it, and with chosen people, each as a viewer or a
// collaborator. A collaborator may also add, remove and reorder songs. Renaming,
// deleting, sharing, the cover and syncing stay with the owner.
package playlistshare

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// Roles, weakest first.
const (
	RoleViewer       = "viewer"
	RoleCollaborator = "collaborator"
	RoleOwner        = "owner"
)

// Visibility values.
const (
	Private  = "private"
	People   = "people"
	Everyone = "everyone"
)

// Kinds of change in a core.PlaylistEvent.
const (
	ChangeSongs   = "songs"
	ChangeDetails = "details"
	ChangeSharing = "sharing"
	ChangeDeleted = "deleted"
)

// TopicChanged carries a core.PlaylistEvent.
const TopicChanged = "playlist.changed"

// MaxMembers is how many people one playlist can be shared with by name.
const MaxMembers = 200

var (
	ErrNotFound = errors.New("playlist not found")
	// ErrNotMember: there is no share by name to leave.
	ErrNotMember = errors.New("this playlist isn't shared with you by name")
	// ErrBadMembers: an unknown person or role, a repeat, or the owner.
	ErrBadMembers = errors.New("each person must be another user of this server, listed once, as viewer or collaborator")
	// ErrMirror: a playlist that follows its source has no songs to edit.
	ErrMirror = errors.New("a synced playlist follows its source, so it can't have collaborators")
)

// Store is the persistence sharing needs. *db.Queries satisfies it.
type Store interface {
	InTx(ctx context.Context, fn func(*db.Queries) error) error
	GetPlaylistAccess(ctx context.Context, arg db.GetPlaylistAccessParams) (db.GetPlaylistAccessRow, error)
	ListPlaylistsForUser(ctx context.Context, userID string) ([]db.ListPlaylistsForUserRow, error)
	ListPlaylistMembers(ctx context.Context, playlistID string) ([]db.ListPlaylistMembersRow, error)
	RemovePlaylistMember(ctx context.Context, arg db.RemovePlaylistMemberParams) (int64, error)
	ListPeople(ctx context.Context, id string) ([]db.ListPeopleRow, error)
	ListUsernames(ctx context.Context, ids []string) ([]db.ListUsernamesRow, error)
}

// Publisher sends events. *events.Bus satisfies it.
type Publisher interface {
	Publish(ev events.Event)
}

// Service holds no state, so several may share one store.
type Service struct {
	store Store
	bus   Publisher // may be nil: then nobody is told
	now   func() time.Time
}

func New(store Store, bus Publisher) *Service {
	return &Service{store: store, bus: bus, now: time.Now}
}

// Access is how a playlist relates to one user.
type Access struct {
	// Role is empty when it isn't shared with them.
	Role       string
	OwnerID    string
	OwnerName  string
	Visibility string
	// Mirror: the playlist follows its source, so nobody edits its songs.
	Mirror bool
}

// CanView reports whether the user may open, play and copy the playlist.
func (a Access) CanView() bool { return a.Role != "" }

// CanEdit reports whether the user may change which songs are in it.
func (a Access) CanEdit() bool { return a.Role == RoleOwner || a.Role == RoleCollaborator }

// CanManage reports whether the playlist is theirs to run.
func (a Access) CanManage() bool { return a.Role == RoleOwner }

func roleOf(userID string, owner sql.NullString, memberRole string, everyone bool) string {
	switch {
	case userID == "":
		return ""
	case owner.Valid && owner.String == userID:
		return RoleOwner
	case memberRole != "":
		return memberRole
	case everyone:
		return RoleViewer
	}
	return ""
}

func visibility(everyone bool, members int64) string {
	switch {
	case everyone:
		return Everyone
	case members > 0:
		return People
	}
	return Private
}

// Access looks up what userID may do. ErrNotFound means there is no such
// playlist; a playlist that isn't shared with them comes back with no role.
func (s *Service) Access(ctx context.Context, playlistID, userID string) (Access, error) {
	row, err := s.store.GetPlaylistAccess(ctx, db.GetPlaylistAccessParams{UserID: userID, PlaylistID: playlistID})
	if errors.Is(err, sql.ErrNoRows) {
		return Access{}, ErrNotFound
	}
	if err != nil {
		return Access{}, err
	}
	everyone := row.SharedEveryone != 0
	return Access{
		Role:       roleOf(userID, row.OwnerUserID, row.MemberRole, everyone),
		OwnerID:    row.OwnerUserID.String,
		OwnerName:  row.OwnerName,
		Visibility: visibility(everyone, row.MemberCount),
		Mirror:     row.Mode != "once",
	}, nil
}

// List returns every playlist userID can see through ownership or sharing, with
// their access to each. The playlists' sharing fields are left to the caller.
func (s *Service) List(ctx context.Context, userID string) ([]core.SyncedPlaylist, []Access, error) {
	rows, err := s.store.ListPlaylistsForUser(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	list, access := make([]core.SyncedPlaylist, 0, len(rows)), make([]Access, 0, len(rows))
	for _, r := range rows {
		everyone := r.SharedEveryone != 0
		list = append(list, core.SyncedPlaylist{
			ID: r.ID, Source: r.Source, ExternalID: r.ExternalID,
			Name: r.Name, CoverURL: r.CoverUrl, Mode: r.Mode,
			SyncEnabled: r.SyncEnabled != 0, SyncIntervalSec: int(r.SyncIntervalSec),
			AutoDownload: r.AutoDownload != 0, LastSyncedAt: r.LastSyncedAt,
			TrackCount: int(r.TrackCount),
		})
		access = append(access, Access{
			Role:       roleOf(userID, r.OwnerUserID, r.MemberRole, everyone),
			OwnerID:    r.OwnerUserID.String,
			OwnerName:  r.OwnerName,
			Visibility: visibility(everyone, r.MemberCount),
			Mirror:     r.Mode != "once",
		})
	}
	return list, access, nil
}

// Member is one person a playlist is shared with by name.
type Member struct {
	ID       string `json:"id"`
	Username string `json:"username,omitempty"`
	Role     string `json:"role"`
}

// Sharing is who can see a playlist besides its owner.
type Sharing struct {
	Everyone bool     `json:"everyone"`
	Members  []Member `json:"members"`
}

// Get returns a playlist's sharing.
func (s *Service) Get(ctx context.Context, playlistID string) (Sharing, error) {
	a, err := s.Access(ctx, playlistID, "")
	if err != nil {
		return Sharing{}, err
	}
	rows, err := s.store.ListPlaylistMembers(ctx, playlistID)
	if err != nil {
		return Sharing{}, err
	}
	out := Sharing{Everyone: a.Visibility == Everyone, Members: make([]Member, 0, len(rows))}
	for _, r := range rows {
		out.Members = append(out.Members, Member{ID: r.UserID, Username: r.Username, Role: r.Role})
	}
	return out, nil
}

// Set replaces a playlist's sharing. Everyone who could see it before or can
// see it now is told.
func (s *Service) Set(ctx context.Context, playlistID string, want Sharing) error {
	a, err := s.Access(ctx, playlistID, "")
	if err != nil {
		return err
	}
	if len(want.Members) > MaxMembers {
		return ErrBadMembers
	}
	ids := make([]string, 0, len(want.Members))
	seen := map[string]bool{"": true, a.OwnerID: true}
	for _, m := range want.Members {
		if seen[m.ID] || (m.Role != RoleViewer && m.Role != RoleCollaborator) {
			return ErrBadMembers
		}
		if m.Role == RoleCollaborator && a.Mirror {
			return ErrMirror
		}
		seen[m.ID] = true
		ids = append(ids, m.ID)
	}
	if len(ids) > 0 {
		known, err := s.store.ListUsernames(ctx, ids)
		if err != nil {
			return err
		}
		if len(known) != len(ids) {
			return ErrBadMembers
		}
	}

	before := s.audience(ctx, playlistID)
	now := s.now().Unix()
	err = s.store.InTx(ctx, func(q *db.Queries) error {
		everyone := int64(0)
		if want.Everyone {
			everyone = 1
		}
		n, err := q.SetPlaylistSharedEveryone(ctx, db.SetPlaylistSharedEveryoneParams{SharedEveryone: everyone, ID: playlistID})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		if err := q.ClearPlaylistMembers(ctx, playlistID); err != nil {
			return err
		}
		for _, m := range want.Members {
			if err := q.AddPlaylistMember(ctx, db.AddPlaylistMemberParams{
				PlaylistID: playlistID, UserID: m.ID, Role: m.Role, AddedAt: now,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.publish(playlistID, ChangeSharing, before, s.audience(ctx, playlistID))
	return nil
}

// Leave removes a share made with userID by name. A playlist shared with
// everyone stays visible to them.
func (s *Service) Leave(ctx context.Context, playlistID, userID string) error {
	before := s.audience(ctx, playlistID)
	n, err := s.store.RemovePlaylistMember(ctx, db.RemovePlaylistMemberParams{PlaylistID: playlistID, UserID: userID})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotMember
	}
	s.publish(playlistID, ChangeSharing, before)
	return nil
}

// People lists who exceptID could share with: every enabled user, by name.
func (s *Service) People(ctx context.Context, exceptID string) ([]core.PersonRef, error) {
	rows, err := s.store.ListPeople(ctx, exceptID)
	if err != nil {
		return nil, err
	}
	out := make([]core.PersonRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, core.PersonRef{ID: r.ID, Username: r.Username})
	}
	return out, nil
}

// NameAdders fills in the names of the people who added songs, and drops the
// ones who no longer exist.
func (s *Service) NameAdders(ctx context.Context, tracks []core.AlbumDetailTrack) error {
	names := map[string]string{}
	var ids []string
	for _, t := range tracks {
		if t.AddedBy == nil {
			continue
		}
		if _, ok := names[t.AddedBy.ID]; !ok {
			names[t.AddedBy.ID] = ""
			ids = append(ids, t.AddedBy.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.store.ListUsernames(ctx, ids)
	if err != nil {
		return err
	}
	for _, r := range rows {
		names[r.ID] = r.Username
	}
	for i := range tracks {
		by := tracks[i].AddedBy
		if by == nil {
			continue
		}
		if names[by.ID] == "" {
			tracks[i].AddedBy = nil
			continue
		}
		tracks[i].AddedBy = &core.PersonRef{ID: by.ID, Username: names[by.ID]}
	}
	return nil
}

// Changed tells everyone who can see the playlist about a change.
func (s *Service) Changed(ctx context.Context, playlistID, change string) {
	s.publish(playlistID, change, s.audience(ctx, playlistID))
}

// Deleting returns a func to call once the playlist is gone. Who could see it
// has to be read before that.
func (s *Service) Deleting(ctx context.Context, playlistID string) func() {
	who := s.audience(ctx, playlistID)
	return func() { s.publish(playlistID, ChangeDeleted, who) }
}

// audience is who can see a playlist.
type audience struct {
	everyone bool
	ids      []string
}

// audience is best effort: if it can't be read, people see the change on their
// next fetch instead of at once. It outlives a client that hangs up.
func (s *Service) audience(ctx context.Context, playlistID string) audience {
	if s.bus == nil {
		return audience{}
	}
	ctx = context.WithoutCancel(ctx)
	a, err := s.Access(ctx, playlistID, "")
	if err != nil {
		return audience{}
	}
	members, err := s.store.ListPlaylistMembers(ctx, playlistID)
	if err != nil {
		return audience{}
	}
	out := audience{everyone: a.Visibility == Everyone}
	if a.OwnerID != "" {
		out.ids = append(out.ids, a.OwnerID)
	}
	for _, m := range members {
		out.ids = append(out.ids, m.UserID)
	}
	return out
}

func (s *Service) publish(playlistID, change string, who ...audience) {
	if s.bus == nil {
		return
	}
	ev := core.PlaylistEvent{PlaylistID: playlistID, Change: change}
	for _, a := range who {
		ev.Everyone = ev.Everyone || a.everyone
		ev.UserIDs = append(ev.UserIDs, a.ids...)
	}
	if !ev.Everyone && len(ev.UserIDs) == 0 {
		return
	}
	s.bus.Publish(events.Event{Topic: TopicChanged, Payload: ev})
}
