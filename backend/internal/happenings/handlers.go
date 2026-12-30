// Package happenings serves what each person has been told about their plans.
// Other packages record happenings in the same transaction as the change itself.
package happenings

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"
	"joinme/backend/internal/database"
)

type Handler struct {
	Queries    *database.Queries
	DemoUserID pgtype.UUID
}

func (handler Handler) List(w http.ResponseWriter, request *http.Request) {
	var before pgtype.Int8
	if raw := request.URL.Query().Get("before"); raw != "" {
		sequence, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || sequence < 1 {
			http.Error(w, "before must be a positive sequence", http.StatusBadRequest)
			return
		}
		before = pgtype.Int8{Int64: sequence, Valid: true}
	}
	if !handler.DemoUserID.Valid {
		http.Error(w, "demo user is not configured", http.StatusServiceUnavailable)
		return
	}
	page, err := handler.Queries.ListHappenings(request.Context(), database.ListHappeningsParams{
		UserID: handler.DemoUserID, BeforeSequence: before,
	})
	if err != nil {
		log.Printf("list happenings: %v", err)
		http.Error(w, "could not load your happenings", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(page)
}

// Seen clears the red count up to the newest happening the phone has shown.
func (handler Handler) Seen(w http.ResponseWriter, request *http.Request) {
	var input struct {
		Sequence string `json:"sequence"`
	}
	if !decodeBody(w, request, &input) {
		return
	}
	sequence, err := strconv.ParseInt(input.Sequence, 10, 64)
	if err != nil || sequence < 0 {
		http.Error(w, "sequence must be a whole number in a string", http.StatusBadRequest)
		return
	}
	if !handler.DemoUserID.Valid {
		http.Error(w, "demo user is not configured", http.StatusServiceUnavailable)
		return
	}
	if err = handler.Queries.MarkHappeningsSeen(request.Context(), database.MarkHappeningsSeenParams{
		UserID: handler.DemoUserID, Sequence: sequence,
	}); err != nil {
		log.Printf("mark happenings seen: %v", err)
		http.Error(w, "could not save what you have seen", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Read marks one line's rows, or everything up to a sequence. Ids that belong to
// someone else are ignored.
func (handler Handler) Read(w http.ResponseWriter, request *http.Request) {
	var input struct {
		IDs        []pgtype.UUID `json:"ids"`
		AllThrough *string       `json:"all_through"`
	}
	if !decodeBody(w, request, &input) {
		return
	}
	if (len(input.IDs) == 0) == (input.AllThrough == nil) || len(input.IDs) > 1000 {
		http.Error(w, "send either 1 to 1000 ids or all_through", http.StatusBadRequest)
		return
	}
	var allThrough int64
	if input.AllThrough != nil {
		var err error
		if allThrough, err = strconv.ParseInt(*input.AllThrough, 10, 64); err != nil || allThrough < 0 {
			http.Error(w, "all_through must be a whole number in a string", http.StatusBadRequest)
			return
		}
	}
	if !handler.DemoUserID.Valid {
		http.Error(w, "demo user is not configured", http.StatusServiceUnavailable)
		return
	}
	var err error
	if input.AllThrough != nil {
		err = handler.Queries.MarkAllHappeningsRead(request.Context(), database.MarkAllHappeningsReadParams{
			UserID: handler.DemoUserID, Sequence: allThrough,
		})
	} else {
		err = handler.Queries.MarkHappeningsRead(request.Context(), database.MarkHappeningsReadParams{
			UserID: handler.DemoUserID, Ids: input.IDs,
		})
	}
	if err != nil {
		log.Printf("mark happenings read: %v", err)
		http.Error(w, "could not mark as read", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Chats lists the chats of the plans this person is in, with unread counts.
func (handler Handler) Chats(w http.ResponseWriter, request *http.Request) {
	if !handler.DemoUserID.Valid {
		http.Error(w, "demo user is not configured", http.StatusServiceUnavailable)
		return
	}
	chats, err := handler.Queries.ListChats(request.Context(), handler.DemoUserID)
	if err != nil {
		log.Printf("list chats: %v", err)
		http.Error(w, "could not load your chats", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(chats)
}

// ChatRead saves the newest message this person has seen in one plan's chat.
func (handler Handler) ChatRead(w http.ResponseWriter, request *http.Request) {
	var eventID pgtype.UUID
	if err := eventID.Scan(request.PathValue("id")); err != nil || !eventID.Valid {
		http.Error(w, "invalid event ID", http.StatusBadRequest)
		return
	}
	var input struct {
		Sequence string `json:"sequence"`
	}
	if !decodeBody(w, request, &input) {
		return
	}
	sequence, err := strconv.ParseInt(input.Sequence, 10, 64)
	if err != nil || sequence < 0 {
		http.Error(w, "sequence must be a whole number in a string", http.StatusBadRequest)
		return
	}
	if !handler.DemoUserID.Valid {
		http.Error(w, "demo user is not configured", http.StatusServiceUnavailable)
		return
	}
	marked, err := handler.Queries.MarkChatRead(request.Context(), database.MarkChatReadParams{
		EventID: eventID, UserID: handler.DemoUserID, Sequence: sequence,
	})
	if err != nil {
		log.Printf("mark chat read: %v", err)
		http.Error(w, "could not save what you have read", http.StatusInternalServerError)
		return
	}
	if marked == 0 {
		http.Error(w, "join this event to access chat", http.StatusForbidden)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// decodeBody reads exactly one JSON object with known fields, or answers 400.
func decodeBody(w http.ResponseWriter, request *http.Request, input any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, request.Body, 65536))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		http.Error(w, "body must contain one JSON object", http.StatusBadRequest)
		return false
	}
	return true
}
