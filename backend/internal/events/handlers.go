package events

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"joinme/backend/internal/activities"
	"joinme/backend/internal/database"
	"joinme/backend/internal/osmplaces"
)

type Handler struct {
	Queries    *database.Queries
	DemoUserID pgtype.UUID
	Pool       *pgxpool.Pool
	// New events one person may create per Lahore day; 0 means no limit.
	DailyEventLimit int
}

// Pins are placed in Lahore, the only city for now.
const pinCity = "lahore"

// The kinds people can pick from the chips; anything else is typed as kind_text.
var approvedKinds = map[database.PlaceType]bool{
	database.PlaceTypeCampus: true, database.PlaceTypeCafe: true, database.PlaceTypeRestaurant: true,
	database.PlaceTypePark: true, database.PlaceTypeMall: true, database.PlaceTypeSportsClub: true,
	database.PlaceTypeStadium: true, database.PlaceTypeCulture: true, database.PlaceTypeHeritage: true,
	database.PlaceTypeHotel: true, database.PlaceTypeExhibition: true, database.PlaceTypeCommunity: true,
}

// A place someone pinned, created together with this event.
type newPlace struct {
	Name        string      `json:"name"`
	Kind        string      `json:"kind,omitempty"`
	KindText    string      `json:"kind_text,omitempty"`
	Coordinates *[2]float64 `json:"coordinates"`
	Private     bool        `json:"private"`
}

func (place *newPlace) validate() error {
	place.Name = strings.TrimSpace(place.Name)
	place.Kind = strings.TrimSpace(place.Kind)
	place.KindText = strings.TrimSpace(place.KindText)
	if length := utf8.RuneCountInString(place.Name); length < 2 || length > 80 || strings.IndexFunc(place.Name, unicode.IsControl) >= 0 {
		return errors.New("the place name must be 2 to 80 characters on one line")
	}
	if (place.Kind == "") == (place.KindText == "") {
		return errors.New("give the place either a kind or a typed kind_text")
	}
	if place.Kind != "" && !approvedKinds[database.PlaceType(place.Kind)] {
		return errors.New("unknown place kind; type it as kind_text instead")
	}
	if length := utf8.RuneCountInString(place.KindText); place.KindText != "" && (length > 40 || strings.IndexFunc(place.KindText, unicode.IsControl) >= 0) {
		return errors.New("kind_text must be 1 to 40 characters on one line")
	}
	if place.Coordinates == nil || place.Coordinates[0] < -180 || place.Coordinates[0] > 180 || place.Coordinates[1] < -90 || place.Coordinates[1] > 90 {
		return errors.New("the place needs coordinates as [longitude, latitude]")
	}
	return nil
}

// validateLength checks when a plan ends against when it starts.
func validateLength(startsAt, endsAt time.Time) error {
	if !endsAt.After(startsAt) {
		return errors.New("end time must be after the start")
	}
	if endsAt.Sub(startsAt) > 24*time.Hour {
		return errors.New("a plan can last at most 24 hours")
	}
	return nil
}

func (handler Handler) CreateEvent(w http.ResponseWriter, request *http.Request) {
	tracking, trackingErr := activities.ReadRequestContext(request)
	if trackingErr != nil {
		http.Error(w, trackingErr.Error(), 400)
		return
	}
	var input struct {
		PlaceID  string    `json:"place_id"`
		NewPlace *newPlace `json:"new_place,omitempty"`
		SpotID   string    `json:"spot_id"`
		Title    string    `json:"title"`
		Type     string    `json:"type"`
		StartsAt time.Time `json:"starts_at"`
		EndsAt   time.Time `json:"ends_at"`
		Capacity int32     `json:"capacity"`
		// Posting a finished plan again, and whether to tell the people who were in it.
		RepeatOf   string `json:"repeat_of,omitempty"`
		TellPeople bool   `json:"tell_people,omitempty"`
	}
	request.Body = http.MaxBytesReader(w, request.Body, 16384)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid event JSON", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		http.Error(w, "body must contain one event object", http.StatusBadRequest)
		return
	}
	input.Title = strings.TrimSpace(input.Title)
	input.Type = strings.TrimSpace(input.Type)
	if input.Title == "" || utf8.RuneCountInString(input.Title) > 200 {
		http.Error(w, "title must contain 1 to 200 characters", http.StatusBadRequest)
		return
	}
	if input.Type == "" || utf8.RuneCountInString(input.Type) > 50 {
		http.Error(w, "type must contain 1 to 50 characters", http.StatusBadRequest)
		return
	}
	if !tracking.ID.Valid && !input.StartsAt.After(time.Now()) {
		http.Error(w, "start time must be in the future", http.StatusBadRequest)
		return
	}
	if err := validateLength(input.StartsAt, input.EndsAt); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if input.Capacity < 1 {
		http.Error(w, "capacity must be positive and includes the host", http.StatusBadRequest)
		return
	}
	var placeID pgtype.UUID
	if input.NewPlace != nil {
		if input.PlaceID != "" || input.SpotID != "" {
			http.Error(w, "send either place_id or new_place, without a spot", http.StatusBadRequest)
			return
		}
		if err := input.NewPlace.validate(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	} else if err := placeID.Scan(input.PlaceID); err != nil || !placeID.Valid {
		http.Error(w, "invalid place ID", http.StatusBadRequest)
		return
	}
	var spotID pgtype.UUID
	if input.SpotID != "" {
		if err := spotID.Scan(input.SpotID); err != nil || !spotID.Valid {
			http.Error(w, "invalid spot ID", http.StatusBadRequest)
			return
		}
	}
	var repeatOf pgtype.UUID
	if input.RepeatOf != "" {
		if err := repeatOf.Scan(input.RepeatOf); err != nil || !repeatOf.Valid {
			http.Error(w, "invalid plan to repeat", http.StatusBadRequest)
			return
		}
	} else if input.TellPeople {
		http.Error(w, "tell_people needs repeat_of", http.StatusBadRequest)
		return
	}
	// Host and initial status are server-owned; sign-in replaces this demo identity later.
	if !handler.DemoUserID.Valid {
		http.Error(w, "demo user is not configured", http.StatusServiceUnavailable)
		return
	}
	statusID, err := handler.Queries.GetScheduledEventStatus(request.Context())
	if err != nil {
		log.Printf("get scheduled event status: %v", err)
		http.Error(w, "event creation is unavailable", http.StatusServiceUnavailable)
		return
	}
	if handler.Pool == nil {
		http.Error(w, "event creation unavailable", 503)
		return
	}
	transaction, err := handler.Pool.Begin(request.Context())
	if err != nil {
		http.Error(w, "could not create event", 500)
		return
	}
	defer transaction.Rollback(request.Context())
	queries := handler.Queries.WithTx(transaction)
	// Serialize matching request IDs, including concurrent first deliveries.
	body, _ := json.Marshal(input)
	requestHash := fmt.Sprintf("%x", sha256.Sum256(body))
	if tracking.ID.Valid {
		if err = queries.LockActivityRequest(request.Context(), tracking.ID.String()); err != nil {
			http.Error(w, "could not lock creation request", 500)
			return
		}
		saved, readErr := queries.GetActivity(request.Context(), tracking.ID)
		if readErr == nil {
			var details struct {
				RequestHash string `json:"request_hash"`
			}
			json.Unmarshal(saved.Details, &details)
			if saved.UserID != handler.DemoUserID || saved.Action != database.ActivityActionEventCreated || details.RequestHash != requestHash || saved.InteractionID != tracking.InteractionID || saved.SessionID != tracking.SessionID {
				http.Error(w, "creation request ID already used with different content", 409)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Location", "/events/"+saved.TrackableID.String())
			w.WriteHeader(201)
			json.NewEncoder(w).Encode(struct {
				ID pgtype.UUID `json:"id"`
			}{saved.TrackableID})
			return
		}
		if !errors.Is(readErr, pgx.ErrNoRows) {
			http.Error(w, "could not read creation request", 500)
			return
		}
	}
	if !input.StartsAt.After(time.Now()) {
		http.Error(w, "start time must be in the future", 400)
		return
	}
	if handler.DailyEventLimit > 0 {
		// One person's creations run one at a time, so two at once cannot both slip under the limit.
		if err = queries.LockActivityRequest(request.Context(), "daily-events:"+handler.DemoUserID.String()); err != nil {
			http.Error(w, "could not create event", 500)
			return
		}
		created, countErr := queries.EventsCreatedToday(request.Context(), handler.DemoUserID)
		if countErr != nil {
			log.Printf("count events created today: %v", countErr)
			http.Error(w, "could not create event", 500)
			return
		}
		if created >= int64(handler.DailyEventLimit) {
			http.Error(w, fmt.Sprintf("You can start %d plans a day. Try again tomorrow.", handler.DailyEventLimit), http.StatusTooManyRequests)
			return
		}
	}
	if input.NewPlace != nil {
		placeID, err = createPinnedPlace(request.Context(), queries, *input.NewPlace, handler.DemoUserID)
		if errors.Is(err, errOutsideCity) {
			http.Error(w, "Pins must be inside Lahore.", http.StatusUnprocessableEntity)
			return
		}
		if err != nil {
			log.Printf("create pinned place: %v", err)
			http.Error(w, "could not create the place", 500)
			return
		}
	}
	if input.NewPlace == nil {
		allowed, placeErr := queries.CanUsePlace(request.Context(), database.CanUsePlaceParams{ID: placeID, UserID: handler.DemoUserID})
		if errors.Is(placeErr, pgx.ErrNoRows) {
			http.Error(w, "place not found", http.StatusNotFound)
			return
		}
		if placeErr != nil {
			log.Printf("check place: %v", placeErr)
			http.Error(w, "could not create event", http.StatusInternalServerError)
			return
		}
		if !allowed {
			http.Error(w, "You can't make a plan at this place. Pick another one.", http.StatusForbidden)
			return
		}
	}
	if repeatOf.Valid {
		if err = checkRepeat(request.Context(), queries, repeatOf, handler.DemoUserID); err != nil {
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				http.Error(w, "plan to repeat not found", http.StatusNotFound)
			case errors.Is(err, errNotInPlan):
				http.Error(w, err.Error(), http.StatusForbidden)
			case errors.Is(err, errPlanNotOver):
				http.Error(w, err.Error(), http.StatusConflict)
			default:
				log.Printf("check repeated plan: %v", err)
				http.Error(w, "could not create event", http.StatusInternalServerError)
			}
			return
		}
	}
	event, err := queries.CreateEvent(request.Context(), database.CreateEventParams{
		HostID: handler.DemoUserID, PlaceID: placeID, SpotID: spotID, StatusID: statusID, Title: input.Title,
		Type: input.Type, StartsAt: pgtype.Timestamptz{Time: input.StartsAt, Valid: true},
		EndsAt: pgtype.Timestamptz{Time: input.EndsAt, Valid: true}, Capacity: input.Capacity,
		RepeatedFrom: repeatOf,
	})
	if err != nil {
		var postgresError *pgconn.PgError
		if errors.As(err, &postgresError) && postgresError.Code == "23503" {
			switch postgresError.ConstraintName {
			case "events_place_id_fkey":
				http.Error(w, "place not found", http.StatusNotFound)
			case "events_spot_place_fkey":
				http.Error(w, "spot not found in selected place", http.StatusBadRequest)
			case "pins_host_id_fkey":
				http.Error(w, "demo user is unavailable; load the demo data", http.StatusServiceUnavailable)
			default:
				http.Error(w, "event creation is unavailable", http.StatusServiceUnavailable)
			}
			return
		}
		log.Printf("create event: %v", err)
		http.Error(w, "could not create event", http.StatusInternalServerError)
		return
	}
	details := map[string]any{"request_hash": requestHash}
	if input.NewPlace != nil {
		details["new_place"] = true
	}
	if repeatOf.Valid {
		told, repeatErr := recordRepeatHappenings(request.Context(), queries, repeatOf, event.ID, handler.DemoUserID, input.TellPeople)
		if repeatErr != nil {
			log.Printf("record repeat happenings: %v", repeatErr)
			http.Error(w, "could not create event", http.StatusInternalServerError)
			return
		}
		details["repeat_of"], details["people_told"] = repeatOf, told
	}
	if err = activities.RecordOutcome(request.Context(), queries, handler.DemoUserID, event.ID,
		database.ActivityActionEventCreated, database.ActivitySourceEventForm, tracking, details); err == nil {
		err = scheduleReminders(request.Context(), queries, event.ID, time.Now(), input.StartsAt)
	}
	if err == nil {
		err = scheduleRepeatQuestion(request.Context(), queries, event.ID, input.EndsAt)
	}
	if err == nil {
		err = recordEventUpdate(request.Context(), queries, event.ID)
	}
	if err == nil {
		err = transaction.Commit(request.Context())
	}
	if err != nil {
		log.Printf("commit event creation: %v", err)
		http.Error(w, "could not create event", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Location", "/events/"+event.ID.String())
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(struct {
		ID pgtype.UUID `json:"id"`
	}{ID: event.ID})
}

func (handler Handler) GetEvent(w http.ResponseWriter, request *http.Request) {
	var eventID pgtype.UUID
	if err := eventID.Scan(request.PathValue("id")); err != nil || !eventID.Valid {
		http.Error(w, "invalid event ID", http.StatusBadRequest)
		return
	}
	event, err := handler.Queries.GetEvent(request.Context(), database.GetEventParams{ID: eventID, ViewerID: handler.DemoUserID})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "event not found", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Printf("get event: %v", err)
		http.Error(w, "could not load event", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(event)
}

// ChangeParticipation serializes all membership changes on the event row.
func (handler Handler) ChangeParticipation(w http.ResponseWriter, request *http.Request) {
	tracking, trackingErr := activities.ReadRequestContext(request)
	if trackingErr != nil {
		http.Error(w, trackingErr.Error(), 400)
		return
	}
	var eventID pgtype.UUID
	if err := eventID.Scan(request.PathValue("id")); err != nil || !eventID.Valid {
		http.Error(w, "invalid event ID", http.StatusBadRequest)
		return
	}
	if !handler.DemoUserID.Valid || handler.Pool == nil {
		http.Error(w, "demo user is not configured", http.StatusServiceUnavailable)
		return
	}
	exists, err := handler.Queries.DemoUserExists(request.Context(), handler.DemoUserID)
	if err != nil || !exists {
		if err != nil {
			log.Printf("get demo user: %v", err)
		}
		http.Error(w, "demo user is unavailable; load the demo data", http.StatusServiceUnavailable)
		return
	}
	transaction, err := handler.Pool.BeginTx(request.Context(), pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		log.Printf("begin participation: %v", err)
		http.Error(w, "could not update participation", http.StatusInternalServerError)
		return
	}
	defer transaction.Rollback(request.Context())
	queries := handler.Queries.WithTx(transaction)
	event, err := queries.LockEventForParticipation(request.Context(), eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "event not found", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Printf("lock event: %v", err)
		http.Error(w, "could not update participation", http.StatusInternalServerError)
		return
	}
	// Read the status after the row lock, using a fresh statement snapshot.
	statusSlug, err := queries.GetEventStatusSlug(request.Context(), event.StatusID)
	if err != nil {
		log.Printf("get participation status: %v", err)
		http.Error(w, "could not update participation", http.StatusInternalServerError)
		return
	}
	// The event lock serializes participation receipts with roster mutations.
	if tracking.ID.Valid {
		if err = queries.LockActivityRequest(request.Context(), tracking.ID.String()); err != nil {
			http.Error(w, "could not lock participation request", 500)
			return
		}
		saved, readErr := queries.GetActivity(request.Context(), tracking.ID)
		if readErr == nil {
			expected := database.ActivityActionParticipationJoined
			if request.Method == http.MethodDelete {
				expected = database.ActivityActionParticipationLeft
			}
			if saved.UserID != handler.DemoUserID || saved.TrackableID != eventID || saved.InteractionID != tracking.InteractionID || saved.SessionID != tracking.SessionID || (saved.Action != expected && !(request.Method == http.MethodPut && saved.Action == database.ActivityActionJoinRejected)) {
				http.Error(w, "participation request ID already used", 409)
				return
			}
			if saved.Action == database.ActivityActionJoinRejected {
				http.Error(w, "this join attempt was rejected; refresh before another attempt", 409)
			} else {
				w.WriteHeader(204)
			}
			return
		}
		if !errors.Is(readErr, pgx.ErrNoRows) {
			http.Error(w, "could not read participation request", 500)
			return
		}
	}
	var changed int64
	var planIsFull bool
	if request.Method == http.MethodDelete {
		if event.HostID == handler.DemoUserID {
			http.Error(w, "the host cannot leave their event", http.StatusConflict)
			return
		}
		changed, err = queries.LeaveEvent(request.Context(), database.LeaveEventParams{EventID: eventID, UserID: handler.DemoUserID})
	} else {
		// This query runs AFTER acquiring the lock, with a fresh READ COMMITTED snapshot.
		participation, readErr := queries.GetEventParticipation(request.Context(), database.GetEventParticipationParams{EventID: eventID, UserID: handler.DemoUserID})
		if readErr != nil {
			log.Printf("read participation: %v", readErr)
			http.Error(w, "could not update participation", http.StatusInternalServerError)
			return
		}
		if !participation.Joined {
			if statusSlug != "scheduled" || !event.StartsAt.Time.After(time.Now()) {
				if err = activities.RecordOutcome(request.Context(), queries, handler.DemoUserID, eventID,
					database.ActivityActionJoinRejected, database.ActivitySourceEventDetails, tracking, map[string]any{"reason": "closed"}); err != nil {
					http.Error(w, "could not record join outcome", 500)
					return
				}
				if err = transaction.Commit(request.Context()); err != nil {
					http.Error(w, "could not record join outcome", 500)
					return
				}
				http.Error(w, "this event is not open for joining", http.StatusConflict)
				return
			}
			if participation.ParticipantCount >= int64(event.Capacity) {
				if err = activities.RecordOutcome(request.Context(), queries, handler.DemoUserID, eventID,
					database.ActivityActionJoinRejected, database.ActivitySourceEventDetails, tracking, map[string]any{"reason": "full"}); err != nil {
					http.Error(w, "could not record join outcome", 500)
					return
				}
				if err = transaction.Commit(request.Context()); err != nil {
					http.Error(w, "could not record join outcome", 500)
					return
				}
				http.Error(w, "this event is full", http.StatusConflict)
				return
			}
			changed, err = queries.JoinEvent(request.Context(), database.JoinEventParams{EventID: eventID, UserID: handler.DemoUserID})
			planIsFull = participation.ParticipantCount+1 >= int64(event.Capacity)
		}
	}
	if err != nil {
		log.Printf("change participation: %v", err)
		http.Error(w, "could not update participation", http.StatusInternalServerError)
		return
	}
	if changed > 0 {
		action := database.ActivityActionParticipationJoined
		if request.Method == http.MethodDelete {
			action = database.ActivityActionParticipationLeft
		}
		if err = activities.RecordOutcome(request.Context(), queries, handler.DemoUserID, eventID,
			action, database.ActivitySourceEventDetails, tracking, nil); err != nil {
			http.Error(w, "could not record participation", 500)
			return
		}
		if request.Method == http.MethodPut {
			err = recordJoinHappenings(request.Context(), queries, eventID, event.HostID, handler.DemoUserID, planIsFull)
		} else if statusSlug == "scheduled" && event.StartsAt.Time.After(time.Now()) {
			// Leaving a plan that is over or off is not news to its host.
			err = recordLeaveHappenings(request.Context(), queries, eventID, event.HostID, handler.DemoUserID)
		}
		if err != nil {
			log.Printf("record participation happenings: %v", err)
			http.Error(w, "could not update participation", 500)
			return
		}
		if err = recordEventUpdate(request.Context(), queries, eventID); err != nil {
			log.Printf("record participation: %v", err)
			http.Error(w, "could not update participation", 500)
			return
		}
	}
	if err = transaction.Commit(request.Context()); err != nil {
		log.Printf("commit participation: %v", err)
		http.Error(w, "could not confirm participation; refresh the event", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (handler Handler) ListUserEvents(w http.ResponseWriter, request *http.Request) {
	section := request.URL.Query().Get("section")
	if section == "" {
		section = "upcoming"
	}
	if section != "upcoming" && section != "past" {
		http.Error(w, "section must be upcoming or past", http.StatusBadRequest)
		return
	}
	var offset int64
	if raw := request.URL.Query().Get("offset"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || parsed < 0 || parsed > 2147483597 {
			http.Error(w, "invalid offset", http.StatusBadRequest)
			return
		}
		offset = parsed
	}
	if !handler.DemoUserID.Valid {
		http.Error(w, "demo user is not configured", http.StatusServiceUnavailable)
		return
	}
	exists, err := handler.Queries.DemoUserExists(request.Context(), handler.DemoUserID)
	if err != nil || !exists {
		if err != nil {
			log.Printf("get demo user: %v", err)
		}
		http.Error(w, "demo user is unavailable; load the demo data", http.StatusServiceUnavailable)
		return
	}
	events, err := handler.Queries.ListUserEvents(request.Context(), database.ListUserEventsParams{
		UserID: handler.DemoUserID, Section: section, PageOffset: int32(offset),
	})
	if err != nil {
		log.Printf("list user events: %v", err)
		http.Error(w, "could not load your events", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(events)
}

func (handler Handler) CancelEvent(w http.ResponseWriter, request *http.Request) {
	var eventID pgtype.UUID
	if err := eventID.Scan(request.PathValue("id")); err != nil || !eventID.Valid {
		http.Error(w, "invalid event ID", http.StatusBadRequest)
		return
	}
	if !handler.DemoUserID.Valid || handler.Pool == nil {
		http.Error(w, "demo user is not configured", http.StatusServiceUnavailable)
		return
	}
	exists, err := handler.Queries.DemoUserExists(request.Context(), handler.DemoUserID)
	if err != nil || !exists {
		if err != nil {
			log.Printf("get demo user: %v", err)
		}
		http.Error(w, "demo user is unavailable; load the demo data", http.StatusServiceUnavailable)
		return
	}
	transaction, err := handler.Pool.BeginTx(request.Context(), pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		log.Printf("begin cancellation: %v", err)
		http.Error(w, "could not cancel event", http.StatusInternalServerError)
		return
	}
	defer transaction.Rollback(request.Context())
	queries := handler.Queries.WithTx(transaction)
	// Share the participation lock so joins cannot race the change.
	event, err := queries.LockEventForParticipation(request.Context(), eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "event not found", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Printf("lock cancellation event: %v", err)
		http.Error(w, "could not cancel event", http.StatusInternalServerError)
		return
	}
	if event.HostID != handler.DemoUserID {
		http.Error(w, "only the host can cancel this event", http.StatusForbidden)
		return
	}
	statusSlug, err := queries.GetEventStatusSlug(request.Context(), event.StatusID)
	if err != nil {
		log.Printf("get cancellation status: %v", err)
		http.Error(w, "could not cancel event", http.StatusInternalServerError)
		return
	}
	if statusSlug == "cancelled" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if statusSlug != "scheduled" || !event.StartsAt.Time.After(time.Now()) {
		http.Error(w, "only upcoming scheduled events can be cancelled", http.StatusConflict)
		return
	}
	statusID, err := queries.GetCancelledEventStatus(request.Context())
	if err != nil {
		log.Printf("get cancelled event status: %v", err)
		http.Error(w, "event cancellation is unavailable", http.StatusServiceUnavailable)
		return
	}
	if err = queries.CancelEvent(request.Context(), database.CancelEventParams{ID: eventID, StatusID: statusID}); err != nil {
		log.Printf("cancel event: %v", err)
		http.Error(w, "could not cancel event", http.StatusInternalServerError)
		return
	}
	if err = activities.RecordOutcome(request.Context(), queries, handler.DemoUserID, eventID,
		database.ActivityActionEventCancelled, database.ActivitySourceEventDetails, activities.RequestContext{},
		map[string]any{"previous_status": statusSlug}); err != nil {
		log.Printf("record cancellation activity: %v", err)
		http.Error(w, "could not cancel event", http.StatusInternalServerError)
		return
	}
	if err = recordCancelHappenings(request.Context(), queries, eventID, event.HostID); err != nil {
		log.Printf("record cancellation happenings: %v", err)
		http.Error(w, "could not cancel event", http.StatusInternalServerError)
		return
	}
	if err = recordEventUpdate(request.Context(), queries, eventID); err != nil {
		log.Printf("record cancellation: %v", err)
		http.Error(w, "could not cancel event", 500)
		return
	}
	if err = transaction.Commit(request.Context()); err != nil {
		log.Printf("commit cancellation: %v", err)
		http.Error(w, "could not confirm cancellation; refresh the event", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (handler Handler) UpdateEvent(w http.ResponseWriter, request *http.Request) {
	var eventID pgtype.UUID
	if err := eventID.Scan(request.PathValue("id")); err != nil || !eventID.Valid {
		http.Error(w, "invalid event ID", http.StatusBadRequest)
		return
	}
	var input struct {
		Title    string    `json:"title"`
		StartsAt time.Time `json:"starts_at"`
		EndsAt   time.Time `json:"ends_at"`
		Capacity int32     `json:"capacity"`
	}
	request.Body = http.MaxBytesReader(w, request.Body, 16384)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid event JSON", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		http.Error(w, "body must contain one event object", http.StatusBadRequest)
		return
	}
	input.Title = strings.TrimSpace(input.Title)
	if input.Title == "" || utf8.RuneCountInString(input.Title) > 200 {
		http.Error(w, "title must contain 1 to 200 characters", http.StatusBadRequest)
		return
	}
	if !input.StartsAt.After(time.Now()) {
		http.Error(w, "start time must be in the future", http.StatusBadRequest)
		return
	}
	if err := validateLength(input.StartsAt, input.EndsAt); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if input.Capacity < 1 {
		http.Error(w, "capacity must be positive and includes the host", http.StatusBadRequest)
		return
	}
	if !handler.DemoUserID.Valid || handler.Pool == nil {
		http.Error(w, "demo user is not configured", http.StatusServiceUnavailable)
		return
	}
	exists, err := handler.Queries.DemoUserExists(request.Context(), handler.DemoUserID)
	if err != nil || !exists {
		if err != nil {
			log.Printf("get demo user: %v", err)
		}
		http.Error(w, "demo user is unavailable; load the demo data", http.StatusServiceUnavailable)
		return
	}
	transaction, err := handler.Pool.BeginTx(request.Context(), pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		log.Printf("begin event edit: %v", err)
		http.Error(w, "could not update event", http.StatusInternalServerError)
		return
	}
	defer transaction.Rollback(request.Context())
	queries := handler.Queries.WithTx(transaction)
	// Share the participation lock so joins cannot race the change.
	event, err := queries.LockEventForParticipation(request.Context(), eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "event not found", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Printf("lock event for editing: %v", err)
		http.Error(w, "could not update event", http.StatusInternalServerError)
		return
	}
	if event.HostID != handler.DemoUserID {
		http.Error(w, "only the host can edit this event", http.StatusForbidden)
		return
	}
	statusSlug, err := queries.GetEventStatusSlug(request.Context(), event.StatusID)
	if err != nil {
		log.Printf("get event edit status: %v", err)
		http.Error(w, "could not update event", http.StatusInternalServerError)
		return
	}
	if statusSlug != "scheduled" || !event.StartsAt.Time.After(time.Now()) {
		http.Error(w, "only upcoming scheduled events can be edited", http.StatusConflict)
		return
	}
	// Read membership after the shared row lock so concurrent joins are included.
	participation, err := queries.GetEventParticipation(request.Context(), database.GetEventParticipationParams{EventID: eventID, UserID: handler.DemoUserID})
	if err != nil {
		log.Printf("read edit participation: %v", err)
		http.Error(w, "could not update event", http.StatusInternalServerError)
		return
	}
	if int64(input.Capacity) < participation.ParticipantCount {
		http.Error(w, "capacity cannot be below the current participant count", http.StatusConflict)
		return
	}
	if !input.StartsAt.After(time.Now()) {
		http.Error(w, "start time must be in the future", http.StatusBadRequest)
		return
	}
	changed, err := queries.UpdateEvent(request.Context(), database.UpdateEventParams{ID: eventID, Title: input.Title, StartsAt: pgtype.Timestamptz{Time: input.StartsAt, Valid: true},
		EndsAt: pgtype.Timestamptz{Time: input.EndsAt, Valid: true}, Capacity: input.Capacity})
	if err != nil {
		log.Printf("update event: %v", err)
		http.Error(w, "could not update event", http.StatusInternalServerError)
		return
	}
	if changed > 0 {
		changes := make(map[string]any)
		if event.Title != input.Title {
			changes["title"] = map[string]bool{"changed": true}
		}
		if event.Capacity != input.Capacity {
			changes["capacity"] = map[string]int32{"before": event.Capacity, "after": input.Capacity}
		}
		// PostgreSQL stores timestamps at microsecond precision, including in history.
		if !event.StartsAt.Time.Equal(input.StartsAt.Truncate(time.Microsecond)) {
			changes["starts_at"] = map[string]time.Time{"before": event.StartsAt.Time, "after": input.StartsAt.Truncate(time.Microsecond)}
		}
		if !event.EndsAt.Time.Equal(input.EndsAt.Truncate(time.Microsecond)) {
			changes["ends_at"] = map[string]time.Time{"before": event.EndsAt.Time, "after": input.EndsAt.Truncate(time.Microsecond)}
		}
		if err = activities.RecordOutcome(request.Context(), queries, handler.DemoUserID, eventID,
			database.ActivityActionEventEdited, database.ActivitySourceEventForm, activities.RequestContext{},
			map[string]any{"changes": changes}); err != nil {
			log.Printf("record edit activity: %v", err)
			http.Error(w, "could not update event", http.StatusInternalServerError)
			return
		}
		if !event.EndsAt.Time.Equal(input.EndsAt.Truncate(time.Microsecond)) {
			if err = scheduleRepeatQuestion(request.Context(), queries, eventID, input.EndsAt); err != nil {
				log.Printf("move repeat question: %v", err)
				http.Error(w, "could not update event", http.StatusInternalServerError)
				return
			}
		}
		if err = recordEditHappenings(request.Context(), queries, eventID, event.HostID, event.StartsAt.Time,
			input.StartsAt.Truncate(time.Microsecond), int64(input.Capacity) > participation.ParticipantCount); err != nil {
			log.Printf("record edit happenings: %v", err)
			http.Error(w, "could not update event", http.StatusInternalServerError)
			return
		}
		if err = recordEventUpdate(request.Context(), queries, eventID); err != nil {
			log.Printf("record edit: %v", err)
			http.Error(w, "could not update event", 500)
			return
		}
	}
	if err = transaction.Commit(request.Context()); err != nil {
		log.Printf("commit event edit: %v", err)
		http.Error(w, "could not confirm event edit; refresh the event", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errOutsideCity = errors.New("pin outside the city")

// createPinnedPlace adds a place someone pinned in the district containing it,
// with a slug unique in that district. Only private places record who made them.
func createPinnedPlace(ctx context.Context, queries *database.Queries, place newPlace, creator pgtype.UUID) (pgtype.UUID, error) {
	district, err := queries.DistrictAt(ctx, database.DistrictAtParams{CitySlug: pinCity, Lng: place.Coordinates[0], Lat: place.Coordinates[1]})
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, errOutsideCity
	}
	if err != nil {
		return pgtype.UUID{}, err
	}
	base := osmplaces.Slugify(place.Name)
	taken, err := queries.PlaceSlugsLike(ctx, database.PlaceSlugsLikeParams{AreaID: district.ID, Base: base})
	if err != nil {
		return pgtype.UUID{}, err
	}
	used := map[string]bool{}
	for _, slug := range taken {
		used[slug] = true
	}
	slug := base
	for number := 2; used[slug]; number++ {
		slug = fmt.Sprintf("%s-%d", base, number)
	}
	params := database.CreatePinnedPlaceParams{
		AreaID: district.ID, Name: place.Name, Type: database.PlaceType(place.Kind),
		Lng: place.Coordinates[0], Lat: place.Coordinates[1], Slug: slug,
	}
	if place.KindText != "" {
		params.Type = database.PlaceTypeOther
		params.KindText = pgtype.Text{String: place.KindText, Valid: true}
	}
	if place.Private {
		params.CreatedBy = creator
	}
	return queries.CreatePinnedPlace(ctx, params)
}

var (
	errNotInPlan   = errors.New("only people who were in a plan can repeat it")
	errPlanNotOver = errors.New("this plan isn't over yet")
)

// checkRepeat locks the old plan, so its morning-after question cannot go out meanwhile,
// and checks this person may repeat it. A cancelled plan can be repeated straight away.
func checkRepeat(ctx context.Context, queries *database.Queries, eventID, userID pgtype.UUID) error {
	event, err := queries.LockEventForParticipation(ctx, eventID)
	if err != nil {
		return err
	}
	participation, err := queries.GetEventParticipation(ctx, database.GetEventParticipationParams{EventID: eventID, UserID: userID})
	if err != nil {
		return err
	}
	if !participation.Joined {
		return errNotInPlan
	}
	status, err := queries.GetEventStatusSlug(ctx, event.StatusID)
	if err != nil {
		return err
	}
	if status == "scheduled" && event.EndsAt.Time.After(time.Now()) {
		return errPlanNotOver
	}
	return nil
}
