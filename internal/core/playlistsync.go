package core

// TrackKey uniquely identifies a track entry in a SyncedPlaylist's tracklist by
// its (Source, ExternalID) pair. Used for reorder operations.
type TrackKey struct {
	Source     string `json:"source"`
	ExternalID string `json:"externalId"`
}

// ExternalPlaylist is a playlist fetched from a SearchSource (e.g. Spotify).
type ExternalPlaylist struct {
	Source     string           `json:"source"`
	ExternalID string           `json:"externalId"`
	Name       string           `json:"name"`
	CoverURL   string           `json:"coverUrl,omitempty"`
	Tracks     []ExternalResult `json:"tracks"`
}

// SyncedPlaylist is the stored synced-playlist summary (no ownership — computed live).
type SyncedPlaylist struct {
	ID              string `json:"id"`
	Source          string `json:"source"`
	ExternalID      string `json:"externalId"`
	Name            string `json:"name"`
	CoverURL        string `json:"coverUrl,omitempty"`
	Mode            string `json:"mode"`
	SyncEnabled     bool   `json:"syncEnabled"`
	SyncIntervalSec int    `json:"syncIntervalSec"`
	AutoDownload    bool   `json:"autoDownload"`
	LastSyncedAt    int64  `json:"lastSyncedAt"`
	TrackCount      int    `json:"trackCount"`
	PlaylistSharing
}

// PlaylistSharing is who a playlist belongs to and what the caller may do with
// it. The API fills it in for the user asking.
type PlaylistSharing struct {
	OwnerID   string `json:"ownerId,omitempty"`
	OwnerName string `json:"ownerName,omitempty"`
	// Visibility is "private", "people" (chosen people) or "everyone".
	Visibility string `json:"visibility,omitempty"`
	// Role is "owner", "collaborator" or "viewer". It is empty for an admin
	// looking at a playlist that isn't shared with them.
	Role string `json:"role,omitempty"`
	// CanEdit: may add, remove and reorder songs.
	CanEdit bool `json:"canEdit"`
	// CanManage: may rename, delete, share and change the cover and syncing.
	CanManage bool `json:"canManage"`
}

// PlaylistEvent tells people that a playlist they can see has changed.
type PlaylistEvent struct {
	PlaylistID string `json:"playlistId"`
	// Change is "songs", "details", "sharing" or "deleted".
	Change string `json:"change"`
	// Who to tell. Never sent.
	UserIDs  []string `json:"-"`
	Everyone bool     `json:"-"`
}

// PersonRef names a user of this server.
type PersonRef struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// SyncedPlaylistDetail adds live per-track ownership (mirrors AlbumDetail).
type SyncedPlaylistDetail struct {
	SyncedPlaylist
	OwnedCount int                `json:"ownedCount"`
	TotalCount int                `json:"totalCount"`
	Tracks     []AlbumDetailTrack `json:"tracks"`
}
