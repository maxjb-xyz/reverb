package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/maxjb-xyz/reverb/internal/play"
	"github.com/maxjb-xyz/reverb/internal/taste"
)

const (
	maxReportItems = 100
	maxReportBytes = 1 << 20
	// maxReportFailures is how many items in a row may fail on our side before
	// the rest are handed back unattempted. With the database stuck, each one
	// would otherwise wait out the busy timeout.
	maxReportFailures = 3
)

// What became of one item of a batch. The client keeps and resends only
// reportError; the other three are final.
const (
	reportRecorded  = "recorded"
	reportDuplicate = "duplicate"
	reportRejected  = "rejected"
	reportError     = "error"
)

type reportResult struct {
	Index    int    `json:"index"`
	ClientID string `json:"clientId"`
	Status   string `json:"status"`
	ID       string `json:"id,omitempty"`
	Error    string `json:"error,omitempty"`
}

// batchPlay is one item of POST /plays/batch. msPlayed and completed are the
// final values when the client already knows how the play ended.
type batchPlay struct {
	ClientID       string `json:"clientId"`
	LibraryTrackID string `json:"libraryTrackId"`
	Title          string `json:"title"`
	Artist         string `json:"artist"`
	Album          string `json:"album"`
	ISRC           string `json:"isrc"`
	DurationMs     int    `json:"durationMs"`
	MsPlayed       int    `json:"msPlayed"`
	Completed      bool   `json:"completed"`
	PlayedAt       int64  `json:"playedAt"`
}

// handlePlaysBatch serves POST /api/v1/plays/batch: up to 100 plays, each with
// a client id, so a client can send what it collected offline and safely send
// it again when it never saw the answer.
func (s *Server) handlePlaysBatch(w http.ResponseWriter, r *http.Request) {
	if s.deps.Play == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "play service unavailable"})
		return
	}
	s.handleReportBatch(w, r, func(ctx context.Context, userID string, raw json.RawMessage) (clientID, id string, repeat bool, err error) {
		var it batchPlay
		if err := json.Unmarshal(raw, &it); err != nil {
			return it.ClientID, "", false, errBadItem
		}
		if problem := reportProblem(it.ClientID, it.PlayedAt, "playedAt"); problem != nil {
			return it.ClientID, "", false, problem
		}
		id, repeat, err = s.recordPlay(ctx, userID, play.PlayInput{
			ClientID: it.ClientID, LibraryTrackID: it.LibraryTrackID, Title: it.Title, Artist: it.Artist,
			Album: it.Album, ISRC: it.ISRC, DurationMs: it.DurationMs, MsPlayed: it.MsPlayed,
			Completed: it.Completed, PlayedAt: it.PlayedAt,
		})
		return it.ClientID, id, repeat, err
	})
}

// handleListensBatch serves POST /api/v1/listens/batch: the same for listens.
// An item is a POST /listens body with clientId and startedAt required.
func (s *Server) handleListensBatch(w http.ResponseWriter, r *http.Request) {
	if s.deps.Taste == nil {
		writeJSON(w, http.StatusServiceUnavailable, errTasteUnavailable)
		return
	}
	s.handleReportBatch(w, r, func(ctx context.Context, userID string, raw json.RawMessage) (clientID, id string, repeat bool, err error) {
		var it taste.ListenInput
		if err := json.Unmarshal(raw, &it); err != nil {
			return it.ClientID, "", false, errBadItem
		}
		if problem := reportProblem(it.ClientID, it.StartedAt, "startedAt"); problem != nil {
			return it.ClientID, "", false, problem
		}
		id, repeat, err = s.deps.Taste.RecordListenOnce(ctx, userID, it)
		return it.ClientID, id, repeat, err
	})
}

// badItem is a permanent problem with one batch item.
type badItem string

func (e badItem) Error() string { return string(e) }

const errBadItem = badItem("item is not a valid object")

// reportProblem checks the fields that are optional elsewhere but required in a
// batch: without an id a resend counts twice, and without a time an offline
// play would be dated when it was sent.
func reportProblem(clientID string, at int64, timeField string) error {
	if clientID == "" {
		return badItem("clientId is required")
	}
	if at == 0 {
		return badItem(timeField + " is required")
	}
	return nil
}

// handleReportBatch runs record for each item and answers 200 with one result
// per item, in order. One bad item never blocks the others.
func (s *Server) handleReportBatch(
	w http.ResponseWriter, r *http.Request,
	record func(ctx context.Context, userID string, raw json.RawMessage) (clientID, id string, repeat bool, err error),
) {
	cu, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var body struct {
		UserID string            `json:"userId"`
		Items  []json.RawMessage `json:"items"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxReportBytes)
	if err := decode(r, &body); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request too large"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	// userId only guards against a mix-up: a browser tab may still hold one
	// user's plays after another signed in elsewhere. It never selects a user.
	// 401 because the reports are fine and may be sent once their owner is back.
	if body.UserID != "" && body.UserID != cu.ID {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "these reports belong to another user"})
		return
	}
	if len(body.Items) == 0 || len(body.Items) > maxReportItems {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "send 1 to " + strconv.Itoa(maxReportItems) + " items"})
		return
	}

	results := make([]reportResult, len(body.Items))
	failures := 0
	for i, raw := range body.Items {
		res := reportResult{Index: i}
		if failures >= maxReportFailures {
			var it struct {
				ClientID string `json:"clientId"`
			}
			_ = json.Unmarshal(raw, &it)
			res.ClientID, res.Status, res.Error = it.ClientID, reportError, "could not be recorded, try again"
			results[i] = res
			continue
		}
		clientID, id, repeat, err := record(r.Context(), cu.ID, raw)
		res.ClientID, res.ID = clientID, id
		var bad badItem
		switch {
		case err == nil && repeat:
			res.Status = reportDuplicate
		case err == nil:
			res.Status = reportRecorded
		case errors.As(err, &bad), errors.Is(err, play.ErrInvalid), errors.Is(err, taste.ErrInvalid):
			res.Status, res.ID, res.Error = reportRejected, "", err.Error()
		default:
			log.Printf("report batch: user=%s item %d: %v", cu.ID, i, err)
			res.Status, res.ID, res.Error = reportError, "", "could not be recorded, try again"
		}
		if res.Status == reportError {
			failures++
		} else {
			failures = 0
		}
		results[i] = res
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}
