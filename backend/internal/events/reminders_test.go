package events

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"joinme/backend/internal/database"
	"joinme/backend/internal/happenings"
)

func TestReminderSteps(t *testing.T) {
	at := func(clock string) time.Time {
		t.Helper()
		parsed, err := time.Parse("2 15:04", clock)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	for _, test := range []struct{ name, now, starts, want string }{
		{"a day ahead", "1 18:00", "2 18:00", "12h0m0s@2 06:00 whatsapp, 6h0m0s@2 12:00 family, 3h0m0s@2 15:00 bring_one_more, 1h30m0s@2 16:30 group_chat, 1h0m0s@2 17:00 last_call"},
		{"twelve hours", "1 06:00", "1 18:00", "6h0m0s@1 12:00 whatsapp, 3h0m0s@1 15:00 family, 1h30m0s@1 16:30 bring_one_more, 1h0m0s@1 17:00 last_call"},
		{"rounds back to the half hour", "1 10:10", "1 15:10", "2h30m0s@1 12:30 whatsapp, 1h15m0s@1 13:30 family, 1h0m0s@1 14:00 last_call"},
		{"one tick sends the later step", "1 10:20", "1 14:40", "2h10m0s@1 12:30 whatsapp, 1h0m0s@1 13:30 last_call"},
		{"a step before posting waits for the next tick", "1 10:10", "1 11:15", "1h0m0s@1 10:30 last_call"},
		{"exactly an hour", "1 10:00", "1 11:00", "1h0m0s@1 10:30 last_call"},
		{"under an hour", "1 10:00", "1 10:59", ""},
	} {
		got := []string{}
		for _, step := range reminderSteps(at(test.now), at(test.starts)) {
			got = append(got, fmt.Sprintf("%s@%s %s", step.before, step.due.Format("2 15:04"), step.tip))
		}
		if strings.Join(got, ", ") != test.want {
			t.Errorf("%s:\n got %s\nwant %s", test.name, strings.Join(got, ", "), test.want)
		}
	}
	// A week: 3.5 days, 1.75 days and so on, with the tips starting again after five.
	week := reminderSteps(at("1 18:00"), at("8 18:00"))
	if len(week) != 8 || week[0].before != 84*time.Hour || week[1].before != 42*time.Hour ||
		week[5].tip != database.SharingTipWhatsapp || week[7].before != time.Hour || week[7].tip != database.SharingTipLastCall {
		t.Fatalf("a week ahead: %+v", week)
	}
}

func TestReminders(t *testing.T) {
	ctx := context.Background()
	pool := happeningsPool(t)
	queries := database.New(pool)
	newUser := func(name string) (id pgtype.UUID) {
		t.Helper()
		if err := pool.QueryRow(ctx, "INSERT INTO users (display_name) VALUES ($1) RETURNING id", name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	sara, ali := newUser("Sara"), newUser("Ali")
	// On a tick, a day from now, so the steps are 12, 6, 3, 1.5 and 1 hours to within a tick.
	start := time.Now().UTC().Truncate(reminderTick).Add(24*time.Hour + reminderTick)
	call := func(user pgtype.UUID, method, event, body string) *httptest.ResponseRecorder {
		t.Helper()
		handler := Handler{Queries: queries, Pool: pool, DemoUserID: user}
		request := httptest.NewRequest(method, "/events/"+event, strings.NewReader(body))
		request.SetPathValue("id", event)
		response := httptest.NewRecorder()
		switch {
		case method == "POST":
			handler.CreateEvent(response, request)
		case method == "PATCH":
			handler.UpdateEvent(response, request)
		case body == "cancel":
			handler.CancelEvent(response, request)
		default:
			handler.ChangeParticipation(response, request)
		}
		if response.Code != 201 && response.Code != 204 {
			t.Fatalf("%s: %d %s", method, response.Code, response.Body.String())
		}
		return response
	}
	newPlan := func() string {
		t.Helper()
		response := call(sara, "POST", "", fmt.Sprintf(`{"new_place":{"name":"Chai Adda","kind":"cafe","coordinates":[74.3456,31.5104]},"title":"Chai","type":"meetup","starts_at":%q,"ends_at":%q,"capacity":4}`, start.Format(time.RFC3339), start.Add(2*time.Hour).Format(time.RFC3339)))
		var created struct{ ID string }
		if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		return created.ID
	}
	// What someone sees about one plan, as "kind tip".
	sees := func(user pgtype.UUID, event string) string {
		t.Helper()
		response := httptest.NewRecorder()
		happenings.Handler{Queries: queries, DemoUserID: user}.List(response, httptest.NewRequest("GET", "/me/happenings", nil))
		var page struct {
			Happenings []struct {
				Kind  string
				Tip   *string
				Event struct {
					ID             string
					AvailableSpots int `json:"available_spots"`
				}
			}
		}
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		lines := []string{}
		for _, line := range page.Happenings {
			if line.Event.ID != event {
				continue
			}
			text := line.Kind
			if line.Tip != nil {
				text += fmt.Sprintf(" %s %d", *line.Tip, line.Event.AvailableSpots)
			}
			lines = append(lines, text)
		}
		return strings.Join(lines, ", ")
	}
	run := func(now time.Time, want int) {
		t.Helper()
		if sent, err := SendDueReminders(ctx, pool, now); err != nil || sent != want {
			t.Fatalf("sent %d, want %d: %v", sent, want, err)
		}
	}
	rows := func(event string) (unsent, sent int) {
		t.Helper()
		if err := pool.QueryRow(ctx, "SELECT count(*) FILTER (WHERE sent_at IS NULL), count(sent_at) FROM reminders WHERE subject_id = $1 AND kind = 'event_starting'", event).Scan(&unsent, &sent); err != nil {
			t.Fatal(err)
		}
		return
	}
	expect := func(user pgtype.UUID, event, want string) {
		t.Helper()
		if got := sees(user, event); got != want {
			t.Fatalf("sees %q, want %q", got, want)
		}
	}

	plan := newPlan()
	if unsent, sent := rows(plan); unsent != 5 || sent != 0 {
		t.Fatalf("a day ahead gets five: %d %d", unsent, sent)
	}
	run(start.Add(-13*time.Hour), 0)
	run(start.Add(-12*time.Hour), 1)
	run(start.Add(-12*time.Hour), 0) // Running again sends nothing twice.
	expect(sara, plan, "nobody_in whatsapp 3")

	// After an outage only the newest missed step goes out, replacing the last one.
	run(start.Add(-3*time.Hour), 1)
	expect(sara, plan, "nobody_in bring_one_more 3")
	if unsent, sent := rows(plan); unsent != 2 || sent != 2 {
		t.Fatalf("missed steps are dropped: %d %d", unsent, sent)
	}

	// Somebody joins: the host's nudge is no longer true, and the next one goes to everyone.
	call(ali, "PUT", plan, "")
	expect(sara, plan, "joined")
	run(start.Add(-90*time.Minute), 1)
	expect(sara, plan, "starts_soon, joined")
	expect(ali, plan, "starts_soon")
	// They leave, and the host's nudges pick up again.
	call(ali, "DELETE", plan, "")
	run(start.Add(-time.Hour), 1)
	expect(sara, plan, "nobody_in last_call 3, left, joined")
	expect(ali, plan, "")

	// A new time starts over; a new title does not.
	edited := newPlan()
	run(start.Add(-12*time.Hour), 1)
	call(sara, "PATCH", edited, fmt.Sprintf(`{"title":"Chai again","starts_at":%q,"ends_at":%q,"capacity":4}`, start.Format(time.RFC3339), start.Add(2*time.Hour).Format(time.RFC3339)))
	if unsent, _ := rows(edited); unsent != 4 {
		t.Fatalf("a new title keeps the schedule: %d", unsent)
	}
	expect(sara, edited, "nobody_in whatsapp 3")
	call(sara, "PATCH", edited, fmt.Sprintf(`{"title":"Chai again","starts_at":%q,"ends_at":%q,"capacity":4}`, start.Add(24*time.Hour).Format(time.RFC3339), start.Add(26*time.Hour).Format(time.RFC3339)))
	if unsent, sent := rows(edited); unsent != 6 || sent != 1 {
		t.Fatalf("a new time starts over: %d %d", unsent, sent)
	}
	expect(sara, edited, "")
	call(sara, "PUT", edited, "cancel")
	if unsent, _ := rows(edited); unsent != 0 {
		t.Fatalf("a cancelled plan has nothing to send: %d", unsent)
	}

	// Nothing goes out once a plan has started, and one broken plan does not stop the rest.
	late, fine := newPlan(), newPlan()
	if _, err := pool.Exec(ctx, "UPDATE events SET starts_at = $2, ends_at = $3 WHERE id = $1", late, start.Add(-14*time.Hour), start.Add(-11*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO reminders (subject_type, subject_id, kind, minutes_before, tip, due_at)
        VALUES ('event', '00000000-0000-4000-8000-00000000dead', 'event_starting', 60, 'last_call', now())`); err != nil {
		t.Fatal(err)
	}
	if sent, err := SendDueReminders(ctx, pool, start.Add(-12*time.Hour)); err == nil || sent != 1 {
		t.Fatalf("sent %d with one broken plan: %v", sent, err)
	}
	expect(sara, late, "")
	expect(sara, fine, "nobody_in whatsapp 3")
	if unsent, _ := rows(late); unsent != 0 {
		t.Fatalf("a started plan has nothing to send: %d", unsent)
	}

	// After 30 days updates leave the app; the rows stay.
	var before, after int
	pool.QueryRow(ctx, "SELECT count(*) FROM happenings").Scan(&before)
	if err := HideOldHappenings(ctx, pool, time.Now().AddDate(0, 0, 29)); err != nil {
		t.Fatal(err)
	}
	expect(sara, fine, "nobody_in whatsapp 3")
	if err := HideOldHappenings(ctx, pool, time.Now().AddDate(0, 0, 31)); err != nil {
		t.Fatal(err)
	}
	expect(sara, fine, "")
	pool.QueryRow(ctx, "SELECT count(*) FROM happenings").Scan(&after)
	if before != after || after == 0 {
		t.Fatalf("rows are kept: %d then %d", before, after)
	}
}
