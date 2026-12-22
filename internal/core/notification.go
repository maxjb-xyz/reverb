package core

// Notification type constants.
const (
	NotifyRequestPending   = "request_pending"
	NotifyRequestApproved  = "request_approved"
	NotifyRequestDenied    = "request_denied"
	NotifyRequestFulfilled = "request_fulfilled"
	NotifyNewRelease       = "new_release"
)

// Notification is the persisted domain entity for an in-app notification.
type Notification struct {
	ID        string `json:"id"`
	UserID    string `json:"userId"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	RequestID string `json:"requestId,omitempty"`
	Read      bool   `json:"read"`
	CreatedAt int64  `json:"createdAt"`
	// Data is what the notification is about, for types that carry it.
	Data *NotificationData `json:"data,omitempty"`
}

// NotificationData is set on new_release notifications.
type NotificationData struct {
	// Releases lists the new releases, newest first. A big batch is cut short;
	// ReleaseCount is always the full number.
	Releases     []NotificationRelease `json:"releases,omitempty"`
	ReleaseCount int                   `json:"releaseCount,omitempty"`
}

// NotificationRelease has what a client needs to show a release and open its
// album page (/album/{source}/{externalId}).
type NotificationRelease struct {
	Source      string `json:"source"`
	ExternalID  string `json:"externalId"`
	Name        string `json:"name"`
	Artist      string `json:"artist"`
	CoverURL    string `json:"coverUrl,omitempty"`
	Kind        string `json:"kind"` // album | single
	ReleaseDate string `json:"releaseDate,omitempty"`
}

// NotificationEvent is the WebSocket payload for a notification targeted at a specific user.
type NotificationEvent struct {
	TargetUserID string       `json:"targetUserId"`
	Notification Notification `json:"notification"`
}
