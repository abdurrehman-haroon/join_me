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

func TestRepeatQuestionTime(t *testing.T) {
	for ends, want := range map[string]string{
		"2027-01-01T20:00:00+05:00": "2027-01-02T11:00:00+05:00", // Friday evening.
		"2027-01-02T01:00:00+05:00": "2027-01-02T11:00:00+05:00", // Past midnight, the same morning.
		"2027-01-02T10:59:00+05:00": "2027-01-02T11:00:00+05:00",
		"2027-01-02T11:00:00+05:00": "2027-01-03T11:00:00+05:00",
		"2027-01-01T21:00:00Z":      "2027-01-02T11:00:00+05:00", // Already the 2nd in Lahore.
	} {
		at, err := time.Parse(time.RFC3339, ends)
		if err != nil {
			t.Fatal(err)
		}
		if got := repeatQuestionAt(at).Format(time.RFC3339); got != want {
			t.Errorf("ends %s: asked %s, want %s", ends, got, want)
		}
	}
}

func TestRepeatPlans(t *testing.T) {
	ctx := context.Background()
	pool := happeningsPool(t)
	queries := database.New(pool)
	exec := func(sql string, arguments ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, arguments...); err != nil {
			t.Fatal(err)
		}
	}
	newUser := func(name string) (id pgtype.UUID) {
		t.Helper()
		if err := pool.QueryRow(ctx, "INSERT INTO users (display_name) VALUES ($1) RETURNING id", name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	sara, ali, hamza, zara := newUser("Sara"), newUser("Ali"), newUser("Hamza"), newUser("Zara")
	as := func(user pgtype.UUID) Handler { return Handler{Queries: queries, Pool: pool, DemoUserID: user} }
	start := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	post := func(user pgtype.UUID, place, extra string) (int, string) {
		t.Helper()
		body := fmt.Sprintf(`{%s,"title":"Chai","type":"meetup","starts_at":%q,"ends_at":%q,"capacity":4%s}`,
			place, start.Format(time.RFC3339), start.Add(2*time.Hour).Format(time.RFC3339), extra)
		response := httptest.NewRecorder()
		as(user).CreateEvent(response, httptest.NewRequest("POST", "/events", strings.NewReader(body)))
		var created struct{ ID string }
		json.Unmarshal(response.Body.Bytes(), &created)
		return response.Code, created.ID
	}
	const publicPin = `"new_place":{"name":"Chai Adda","kind":"cafe","coordinates":[74.3456,31.5104]}`
	const home = `"new_place":{"name":"Sara's home","kind_text":"home","coordinates":[74.3466,31.5114],"private":true}`
	newPlan := func(place string, joiners ...pgtype.UUID) (event, placeID string) {
		t.Helper()
		code, event := post(sara, place, "")
		if code != 201 {
			t.Fatalf("create: %d", code)
		}
		for _, joiner := range joiners {
			request := httptest.NewRequest("PUT", "/events/"+event+"/participation", nil)
			request.SetPathValue("id", event)
			response := httptest.NewRecorder()
			as(joiner).ChangeParticipation(response, request)
			if response.Code != 204 {
				t.Fatalf("join: %d", response.Code)
			}
		}
		if err := pool.QueryRow(ctx, "SELECT place_id::text FROM events WHERE id = $1", event).Scan(&placeID); err != nil {
			t.Fatal(err)
		}
		return event, `"place_id":"` + placeID + `"`
	}
	finish := func(event string) {
		t.Helper()
		exec("UPDATE events SET starts_at = now() - interval '3 hours', ends_at = now() - interval '1 hour' WHERE id = $1", event)
	}
	cancel := func(user pgtype.UUID, event string) {
		t.Helper()
		request := httptest.NewRequest("PUT", "/events/"+event+"/cancellation", nil)
		request.SetPathValue("id", event)
		response := httptest.NewRecorder()
		as(user).CancelEvent(response, request)
		if response.Code != 204 {
			t.Fatalf("cancel: %d", response.Code)
		}
	}
	// The kinds someone sees about one plan, with who hosts it.
	sees := func(user pgtype.UUID, event string) string {
		t.Helper()
		response := httptest.NewRecorder()
		happenings.Handler{Queries: queries, DemoUserID: user}.List(response, httptest.NewRequest("GET", "/me/happenings", nil))
		var page struct {
			Happenings []struct {
				Kind  string
				Event struct {
					ID       string
					HostName string `json:"host_name"`
				}
			}
		}
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		lines := []string{}
		for _, line := range page.Happenings {
			if line.Event.ID == event {
				lines = append(lines, line.Kind+" "+line.Event.HostName)
			}
		}
		return strings.Join(lines, ", ")
	}
	expect := func(user pgtype.UUID, event, want string) {
		t.Helper()
		if got := sees(user, event); got != want {
			t.Fatalf("sees %q, want %q", got, want)
		}
	}
	questions := func(event string) (due []time.Time) {
		t.Helper()
		rows, err := pool.Query(ctx, "SELECT due_at FROM reminders WHERE subject_id = $1 AND kind = 'event_ended' AND sent_at IS NULL", event)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var at time.Time
			if err = rows.Scan(&at); err != nil {
				t.Fatal(err)
			}
			due = append(due, at)
		}
		return due
	}
	run := func(now time.Time, want int) {
		t.Helper()
		if sent, err := SendDueReminders(ctx, pool, now); err != nil || sent != want {
			t.Fatalf("sent %d, want %d: %v", sent, want, err)
		}
	}
	repeat := func(event string, tell bool) string {
		return fmt.Sprintf(`,"repeat_of":%q,"tell_people":%t`, event, tell)
	}

	// Who may repeat, and when.
	plan, place := newPlan(publicPin, ali, hamza)
	if code, _ := post(sara, place, repeat(plan, true)); code != 409 {
		t.Fatalf("repeated a plan that is not over: %d", code)
	}
	finish(plan)
	if code, _ := post(zara, place, repeat(plan, true)); code != 403 {
		t.Fatalf("repeated a plan they were not in: %d", code)
	}
	for extra, want := range map[string]int{
		repeat("00000000-0000-4000-8000-00000000dead", true): 404,
		repeat("x", true):     400,
		`,"tell_people":true`: 400,
	} {
		if code, _ := post(sara, place, extra); code != want {
			t.Fatalf("%s: %d, want %d", extra, code, want)
		}
	}

	// The morning after, the host alone is asked, once. A later end moves the question.
	due := questions(plan)
	if len(due) != 1 || !due[0].Equal(repeatQuestionAt(start.Add(2*time.Hour))) {
		t.Fatalf("one question: %v", due)
	}
	run(due[0].Add(-time.Hour), 0)
	run(due[0], 1)
	run(due[0], 0)
	expect(sara, plan, "do_it_again Sara, joined Sara")
	expect(ali, plan, "")

	// Ali repeats it: Sara's question is settled, and the others hear about the new plan.
	code, second := post(ali, place, repeat(plan, true))
	if code != 201 {
		t.Fatalf("repeat: %d", code)
	}
	expect(sara, plan, "joined Sara")
	expect(sara, second, "repeated Ali")
	expect(hamza, second, "repeated Ali")
	expect(ali, second, "")
	expect(zara, second, "")
	var repeatedFrom string
	var details struct {
		RepeatOf   string `json:"repeat_of"`
		PeopleTold int    `json:"people_told"`
	}
	var raw []byte
	if err := pool.QueryRow(ctx, `SELECT repeated_from::text, details FROM events JOIN activities ON trackable_id = events.id AND action = 'event_created'
        WHERE events.id = $1`, second).Scan(&repeatedFrom, &raw); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(raw, &details) != nil || repeatedFrom != plan || details.RepeatOf != plan || details.PeopleTold != 2 {
		t.Fatalf("link and tracking: %s %s", repeatedFrom, raw)
	}
	// Told people are not in it, and calling it off clears the news.
	cancel(ali, second)
	expect(hamza, second, "")
	if len(questions(second)) != 0 {
		t.Fatal("a cancelled plan has no question")
	}
	// A cancelled plan can be repeated at once, here without telling anyone.
	if code, third := post(ali, place, repeat(second, false)); code != 201 || sees(sara, third) != "" {
		t.Fatalf("quiet repeat: %d", code)
	}

	// Repeating before 11am means the question is never asked.
	early, place := newPlan(publicPin, ali)
	due = questions(early)
	finish(early)
	if code, _ = post(sara, place, repeat(early, true)); code != 201 || len(questions(early)) != 0 {
		t.Fatalf("repeated early: %d", code)
	}

	// Nobody else came: no question.
	alone, _ := newPlan(publicPin)
	finish(alone)
	exec("DELETE FROM reminders WHERE subject_id <> $1 AND sent_at IS NULL", alone)
	run(due[0], 0)
	expect(sara, alone, "")

	// Moving only the end moves the question and leaves the countdown alone.
	moved, _ := newPlan(publicPin, ali)
	var countdown int
	exec("DELETE FROM reminders WHERE subject_id = $1 AND kind = 'event_starting' AND tip = 'whatsapp'", moved)
	pool.QueryRow(ctx, "SELECT count(*) FROM reminders WHERE subject_id = $1 AND kind = 'event_starting'", moved).Scan(&countdown)
	request := httptest.NewRequest("PATCH", "/events/"+moved, strings.NewReader(fmt.Sprintf(`{"title":"Chai","starts_at":%q,"ends_at":%q,"capacity":4}`,
		start.Format(time.RFC3339), start.Add(24*time.Hour).Format(time.RFC3339))))
	request.SetPathValue("id", moved)
	response := httptest.NewRecorder()
	as(sara).UpdateEvent(response, request)
	var after int
	pool.QueryRow(ctx, "SELECT count(*) FROM reminders WHERE subject_id = $1 AND kind = 'event_starting'", moved).Scan(&after)
	if due = questions(moved); response.Code != 204 || len(due) != 1 || !due[0].Equal(repeatQuestionAt(start.Add(24*time.Hour))) || after != countdown {
		t.Fatalf("moved end: %d %v, countdown %d then %d", response.Code, due, countdown, after)
	}

	// A home stays with the person who made it, repeating or not.
	party, homeID := newPlan(home, ali)
	finish(party)
	for _, extra := range []string{"", repeat(party, true)} {
		if code, _ = post(ali, homeID, extra); code != 403 {
			t.Fatalf("used someone's home %q: %d", extra, code)
		}
	}
	for user, want := range map[pgtype.UUID]bool{ali: false, sara: true} {
		detail, err := queries.GetEvent(ctx, database.GetEventParams{ID: uuidOf(t, party), ViewerID: user})
		var shown struct {
			Viewer struct {
				CanUsePlace bool `json:"can_use_place"`
			}
		}
		if err != nil || json.Unmarshal(detail, &shown) != nil || shown.Viewer.CanUsePlace != want {
			t.Fatalf("can use the place: %s %v", detail, err)
		}
	}
	if code, _ = post(ali, publicPin, repeat(party, true)); code != 201 {
		t.Fatalf("repeat somewhere else: %d", code)
	}
	if code, _ = post(sara, homeID, repeat(party, true)); code != 201 {
		t.Fatalf("repeat at your own home: %d", code)
	}
}

func uuidOf(t *testing.T, text string) (id pgtype.UUID) {
	t.Helper()
	if err := id.Scan(text); err != nil {
		t.Fatal(err)
	}
	return id
}
