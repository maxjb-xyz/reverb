package likes

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// Page sizes of the change feed.
const (
	DefaultChangesLimit = 500
	MaxChangesLimit     = 1000
)

// Removed names a like that is gone.
type Removed struct {
	Kind string `json:"kind"`
	Key  string `json:"key"`
}

// Changes is one page of a user's change feed. Added also carries likes whose
// library item changed, such as one that became playable.
type Changes struct {
	Added   []Like    `json:"added"`
	Removed []Removed `json:"removed"`
	Cursor  string    `json:"cursor"`
	HasMore bool      `json:"hasMore"`
	// Reset means the cursor could not be continued. The client must drop the
	// likes it has; this page is the first page of a new full sync.
	Reset bool `json:"reset"`
}

// feedCursor is a position in one user's feed. start is the head of the feed
// when the client's full sync began: removals up to it don't concern it.
type feedCursor struct {
	generation string
	seq, start int64
}

const feedVersion = "c1"

func (c feedCursor) String() string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%s|%s|%d|%d", feedVersion, c.generation, c.seq, c.start)))
}

func parseFeedCursor(s string) (feedCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return feedCursor{}, libindex.ErrBadCursor
	}
	f := strings.Split(string(raw), "|")
	if len(f) != 4 || f[0] != feedVersion || f[1] == "" {
		return feedCursor{}, libindex.ErrBadCursor
	}
	seq, err1 := strconv.ParseInt(f[2], 10, 64)
	start, err2 := strconv.ParseInt(f[3], 10, 64)
	if err1 != nil || err2 != nil || seq < 0 || start < 0 {
		return feedCursor{}, libindex.ErrBadCursor
	}
	return feedCursor{generation: f[1], seq: seq, start: start}, nil
}

// Changes returns what changed in a user's likes after since, oldest change
// first; an empty since starts a full sync. It works like libindex.Changes: a
// like that changes again moves to the end of the feed. It returns
// libindex.ErrNotIndexed while library ids can't be told yet, so a client
// never stores likes as unplayable that aren't.
func (s *Service) Changes(ctx context.Context, userID, since string, limit int) (Changes, error) {
	if limit <= 0 {
		limit = DefaultChangesLimit
	}
	limit = min(limit, MaxChangesLimit)
	var cur feedCursor
	if since != "" {
		var err error
		if cur, err = parseFeedCursor(since); err != nil {
			return Changes{}, err
		}
	}
	ready, err := s.reconcile(ctx, userID, false)
	if err != nil {
		return Changes{}, err
	}
	if !ready && s.index != nil {
		return Changes{}, libindex.ErrNotIndexed
	}
	// A cursor needs the user's generation, so make sure there is one.
	if err := s.q.EnsureLikeState(ctx, db.EnsureLikeStateParams{UserID: userID, Generation: s.idgen()}); err != nil {
		return Changes{}, err
	}

	// One read transaction: the page and the head it reports must agree.
	tx, err := s.sqldb.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Changes{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	st, err := q.GetLikeState(ctx, userID)
	if err != nil {
		return Changes{}, err
	}
	out := Changes{Removed: []Removed{}}
	fresh := feedCursor{generation: st.Generation, start: st.Seq}
	switch {
	case since == "":
		cur = fresh
	case cur.generation != st.Generation, // another user or database
		cur.seq > st.Seq || cur.start > st.Seq, // ahead of us: the database was restored
		max(cur.seq, cur.start) < st.PrunedSeq: // removals it never saw are gone
		cur, out.Reset = fresh, true
	}
	added, err := q.ListChangedLikes(ctx, db.ListChangedLikesParams{UserID: userID, Seq: cur.seq, Limit: int64(limit) + 1})
	if err != nil {
		return Changes{}, err
	}
	gone, err := q.ListLikeTombstones(ctx, db.ListLikeTombstonesParams{UserID: userID, Seq: max(cur.seq, cur.start), Limit: int64(limit) + 1})
	if err != nil {
		return Changes{}, err
	}
	var rows []db.Like
	for n := 0; len(added) > 0 || len(gone) > 0; n++ {
		if n == limit {
			out.HasMore = true
			break
		}
		if len(gone) == 0 || (len(added) > 0 && added[0].Seq < gone[0].Seq) {
			rows = append(rows, added[0])
			cur.seq, added = added[0].Seq, added[1:]
		} else {
			out.Removed = append(out.Removed, Removed{Kind: gone[0].Kind, Key: gone[0].TargetKey})
			cur.seq, gone = gone[0].Seq, gone[1:]
		}
	}
	if !out.HasMore {
		cur.seq = st.Seq
	}
	out.Cursor = cur.String()
	_ = tx.Rollback() // done reading the feed; the library index is read on its own
	out.Added, err = s.hydrate(ctx, rows, ready)
	return out, err
}
