package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"joinme/backend/internal/database"
	"joinme/backend/internal/happenings"
	"joinme/backend/internal/realtime"
	"joinme/backend/migrations"
)

type happeningLine struct {
	ID    string   `json:"id"`
	IDs   []string `json:"ids"`
	Kind  string   `json:"kind"`
	Read  bool     `json:"read"`
	Event struct {
		ID     string `json:"id"`
		IsHost bool   `json:"is_host"`
	} `json:"event"`
	People []struct {
		DisplayName string `json:"display_name"`
	} `json:"people"`
	StartsAtBefore *time.Time `json:"starts_at_before"`
	StartsAtAfter  *time.Time `json:"starts_at_after"`
}

type happeningPage struct {
	Sequence    string          `json:"sequence"`
	UnseenCount int             `json:"unseen_count"`
	NextBefore  *string         `json:"next_before"`
	Happenings  []happeningLine `json:"happenings"`
}

// happeningsPool gives a test its own schema with every migration and Lahore's districts.
func happeningsPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL for PostGIS integration checks")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := fmt.Sprintf("happenings_test_%d", time.Now().UnixNano())
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE") })
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err = migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	seed, err := os.ReadFile("../../seeds/lahore_districts.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, string(seed)); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestHappenings(t *testing.T) {
	ctx := context.Background()
	pool := happeningsPool(t)
	var err error
	queries := database.New(pool)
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
	newPlan := func(host pgtype.UUID, capacity int) string {
		t.Helper()
		body := fmt.Sprintf(`{"new_place":{"name":"Chai Adda","kind":"cafe","coordinates":[74.3456,31.5104]},"title":"Chai","type":"meetup","starts_at":%q,"ends_at":%q,"capacity":%d}`,
			start.Format(time.RFC3339), start.Add(2*time.Hour).Format(time.RFC3339), capacity)
		response := httptest.NewRecorder()
		as(host).CreateEvent(response, httptest.NewRequest("POST", "/events", strings.NewReader(body)))
		var created struct {
			ID string `json:"id"`
		}
		if response.Code != 201 || json.Unmarshal(response.Body.Bytes(), &created) != nil {
			t.Fatalf("create plan: %d %s", response.Code, response.Body.String())
		}
		return created.ID
	}
	send := func(user pgtype.UUID, method, action, event, body string) int {
		request := httptest.NewRequest(method, "/events/"+event, strings.NewReader(body))
		request.SetPathValue("id", event)
		response := httptest.NewRecorder()
		switch action {
		case "participation":
			as(user).ChangeParticipation(response, request)
		case "edit":
			as(user).UpdateEvent(response, request)
		case "cancel":
			as(user).CancelEvent(response, request)
		}
		return response.Code
	}
	must := func(code int) {
		t.Helper()
		if code != 204 {
			t.Fatalf("unexpected status %d", code)
		}
	}
	updates := func(user pgtype.UUID, query string) happeningPage {
		t.Helper()
		response := httptest.NewRecorder()
		happenings.Handler{Queries: queries, DemoUserID: user}.List(response, httptest.NewRequest("GET", "/me/happenings"+query, nil))
		var page happeningPage
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &page) != nil {
			t.Fatalf("list: %d %s", response.Code, response.Body.String())
		}
		return page
	}
	kinds := func(page happeningPage) string {
		names := []string{}
		for _, line := range page.Happenings {
			names = append(names, line.Kind)
		}
		return strings.Join(names, ",")
	}
	put := func(user pgtype.UUID, path, body string) int {
		handler := happenings.Handler{Queries: queries, DemoUserID: user}
		response := httptest.NewRecorder()
		request := httptest.NewRequest("PUT", path, strings.NewReader(body))
		if strings.HasSuffix(path, "seen") {
			handler.Seen(response, request)
		} else {
			handler.Read(response, request)
		}
		return response.Code
	}

	plan := newPlan(sara, 4)
	if page := updates(sara, ""); len(page.Happenings) != 0 || page.UnseenCount != 0 || page.Sequence != "0" {
		t.Fatalf("a new plan tells nobody: %+v", page)
	}
	must(send(ali, "PUT", "participation", plan, ""))
	must(send(ali, "PUT", "participation", plan, "")) // Joining twice is one join.
	must(send(hamza, "PUT", "participation", plan, ""))
	page := updates(sara, "")
	if kinds(page) != "joined" || page.UnseenCount != 1 || len(page.Happenings[0].IDs) != 2 || !page.Happenings[0].Event.IsHost ||
		page.Happenings[0].People[0].DisplayName != "Hamza" || page.Happenings[0].People[1].DisplayName != "Ali" {
		t.Fatalf("two joins should share one line: %+v", page)
	}
	if kinds(updates(ali, "")) != "" {
		t.Fatal("joiners are not told about other joiners")
	}

	// Seen clears the count and leaves the line bold; someone else cannot read it for her.
	must(put(sara, "/me/happenings/seen", `{"sequence":"999"}`))
	idsJSON, _ := json.Marshal(page.Happenings[0].IDs)
	must(put(ali, "/me/happenings/read", `{"ids":`+string(idsJSON)+`}`))
	if page = updates(sara, ""); page.UnseenCount != 0 || page.Happenings[0].Read {
		t.Fatalf("seen but unread: %+v", page)
	}
	must(put(sara, "/me/happenings/read", `{"ids":`+string(idsJSON)+`}`))

	// The last spot: the host hears both, the others hear it is full, the joiner nothing.
	must(send(zara, "PUT", "participation", plan, ""))
	page = updates(sara, "")
	if kinds(page) != "full,joined,joined" || page.UnseenCount != 2 || page.Happenings[1].Read || len(page.Happenings[1].IDs) != 1 || !page.Happenings[2].Read {
		t.Fatalf("host after the last join: %+v", page)
	}
	if kinds(updates(ali, "")) != "full" || kinds(updates(hamza, "")) != "full" || kinds(updates(zara, "")) != "" {
		t.Fatal("full goes to everyone but the last joiner")
	}
	// A spot opens, so nobody is told it is full any more.
	must(send(zara, "DELETE", "participation", plan, ""))
	if got := kinds(updates(sara, "")); got != "left,joined,joined" {
		t.Fatalf("host after a leave: %s", got)
	}
	if kinds(updates(ali, "")) != "" {
		t.Fatal("full should be hidden once a spot opens")
	}
	var hiddenRows int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM happenings WHERE NOT is_active").Scan(&hiddenRows); err != nil || hiddenRows != 3 {
		t.Fatalf("hidden rows are kept: %d %v", hiddenRows, err)
	}

	// Only a new start is news; a new title or end is not. The host is never told about their own edit.
	later := start.Add(time.Hour)
	must(send(sara, "PATCH", "edit", plan, fmt.Sprintf(`{"title":"Chai","starts_at":%q,"ends_at":%q,"capacity":4}`, start.Format(time.RFC3339), start.Add(3*time.Hour).Format(time.RFC3339))))
	must(send(sara, "PATCH", "edit", plan, fmt.Sprintf(`{"title":"Chai again","starts_at":%q,"ends_at":%q,"capacity":4}`, start.Format(time.RFC3339), start.Add(2*time.Hour).Format(time.RFC3339))))
	if kinds(updates(ali, "")) != "" {
		t.Fatal("a new title or a new end should tell nobody")
	}
	must(send(sara, "PATCH", "edit", plan, fmt.Sprintf(`{"title":"Chai again","starts_at":%q,"ends_at":%q,"capacity":4}`, later.Format(time.RFC3339), later.Add(2*time.Hour).Format(time.RFC3339))))
	page = updates(ali, "")
	if kinds(page) != "changed" || !page.Happenings[0].StartsAtBefore.Equal(start) || !page.Happenings[0].StartsAtAfter.Equal(later) || page.Happenings[0].Event.IsHost {
		t.Fatalf("time change: %+v", page)
	}
	if got := kinds(updates(sara, "")); got != "left,joined,joined" {
		t.Fatalf("host after their own edit: %s", got)
	}

	// Every number handed out also queued a live nudge, in one unbroken series.
	var unmatched int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM realtime_streams AS stream WHERE target_type = 'user_happenings'
        AND last_sequence <> (SELECT count(*) FROM realtime_outbox WHERE target_type = stream.target_type AND target_id = stream.target_id)`).Scan(&unmatched); err != nil || unmatched != 0 {
		t.Fatalf("streams without matching nudges: %d %v", unmatched, err)
	}

	must(send(sara, "PUT", "cancel", plan, ""))
	must(send(sara, "PUT", "cancel", plan, ""))
	if kinds(updates(ali, "")) != "cancelled" || kinds(updates(hamza, "")) != "cancelled" {
		t.Fatal("a cancelled plan replaces what no longer matters")
	}
	must(send(hamza, "DELETE", "participation", plan, ""))
	if got := kinds(updates(sara, "")); got != "left,joined,joined" || len(updates(sara, "").Happenings[0].IDs) != 1 {
		t.Fatalf("leaving a cancelled plan is not news: %s", got)
	}

	// Tracking accepts only your own happenings.
	aliLine := updates(ali, "").Happenings[0].ID
	for user, want := range map[pgtype.UUID]bool{ali: true, sara: false} {
		var lineID pgtype.UUID
		lineID.Scan(aliLine)
		found, err := queries.ActivityTargetExists(ctx, database.ActivityTargetExistsParams{
			TrackableType: database.ActivityTrackableTypeHappening, TrackableID: lineID, UserID: user})
		if err != nil || found != want {
			t.Fatalf("tracking target: %v %v", found, err)
		}
	}

	// Mark all read stops at what the phone had shown.
	must(put(ali, "/me/happenings/read", `{"all_through":"0"}`))
	if updates(ali, "").Happenings[0].Read {
		t.Fatal("read past what was shown")
	}
	must(put(ali, "/me/happenings/read", fmt.Sprintf(`{"all_through":%q}`, updates(ali, "").Sequence)))
	if !updates(ali, "").Happenings[0].Read {
		t.Fatal("mark all read")
	}

	for _, body := range []string{`{}`, `{"ids":[]}`, `{"ids":["x"]}`, `{"all_through":"x"}`, `{"all_through":1}`, `{"ids":` + string(idsJSON) + `,"all_through":"1"}`, `{"all_through":"1"}{}`, `{"user_id":"1"}`} {
		if code := put(ali, "/me/happenings/read", body); code != 400 {
			t.Fatalf("accepted %s: %d", body, code)
		}
	}

	// Paging: 51 plans' lines come back as 50 and then 1.
	if _, err = pool.Exec(ctx, `WITH plans AS (
            INSERT INTO events (host_id, title, type, place_id, status_id, starts_at, ends_at, capacity)
            SELECT host_id, 'Plan', type, place_id, status_id, starts_at, ends_at, capacity FROM events, generate_series(1, 51) WHERE events.id = $1 RETURNING id)
        INSERT INTO happenings (user_id, subject_type, subject_id, kind, sequence)
        SELECT $2, 'event', id, 'cancelled', row_number() OVER () FROM plans`, plan, zara); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO realtime_streams (target_type, target_id, last_sequence) VALUES ('user_happenings', $1, 51)
        ON CONFLICT (target_type, target_id) DO UPDATE SET last_sequence = 51`, zara); err != nil {
		t.Fatal(err)
	}
	first := updates(zara, "")
	if len(first.Happenings) != 50 || first.NextBefore == nil {
		t.Fatalf("first page: %d %v", len(first.Happenings), first.NextBefore)
	}
	if last := updates(zara, "?before="+*first.NextBefore); len(last.Happenings) != 1 || last.NextBefore != nil {
		t.Fatalf("last page: %d", len(last.Happenings))
	}

	// Chats: unread counts other people's messages since you joined or last read.
	type chatsPage struct {
		UnreadChats int `json:"unread_chats"`
		Chats       []struct {
			Event       struct{ ID, Title string }
			UnreadCount int `json:"unread_count"`
			LastMessage *struct {
				Body       string
				Sequence   string
				SenderName string `json:"sender_name"`
				FromYou    bool   `json:"from_you"`
				FromHost   bool   `json:"from_host"`
			} `json:"last_message"`
		}
	}
	chats := func(user pgtype.UUID) chatsPage {
		t.Helper()
		response := httptest.NewRecorder()
		happenings.Handler{Queries: queries, DemoUserID: user}.Chats(response, httptest.NewRequest("GET", "/me/chats", nil))
		var page chatsPage
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &page) != nil {
			t.Fatalf("chats: %d %s", response.Code, response.Body.String())
		}
		return page
	}
	say := func(user pgtype.UUID, event, body string) {
		t.Helper()
		var messageID string
		pool.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&messageID)
		content := fmt.Sprintf(`{"id":%q,"body":%q}`, messageID, body)
		// The same message sent twice counts and nudges once.
		for range 2 {
			request := httptest.NewRequest("POST", "/events/"+event+"/messages", strings.NewReader(content))
			request.SetPathValue("id", event)
			response := httptest.NewRecorder()
			as(user).Messages(response, request)
			must(response.Code)
		}
	}
	readChat := func(user pgtype.UUID, event, body string) int {
		request := httptest.NewRequest("PUT", "/events/"+event+"/chat-read", strings.NewReader(body))
		request.SetPathValue("id", event)
		response := httptest.NewRecorder()
		happenings.Handler{Queries: queries, DemoUserID: user}.ChatRead(response, request)
		return response.Code
	}
	chatPlan := newPlan(zara, 4)
	must(send(ali, "PUT", "participation", chatPlan, ""))
	if page := chats(zara); page.UnreadChats != 0 || len(page.Chats) != 1 || page.Chats[0].LastMessage != nil {
		t.Fatalf("a quiet chat is listed: %+v", page)
	}
	before := updates(ali, "")
	say(zara, chatPlan, "Bring cash")
	say(ali, chatPlan, "Will do")
	say(zara, chatPlan, "See you at 6")
	after := updates(ali, "")
	if before.Sequence == after.Sequence || len(after.Happenings) != len(before.Happenings) {
		t.Fatalf("messages nudge without adding updates: %s then %s", before.Sequence, after.Sequence)
	}
	page1 := chats(ali)
	if top := page1.Chats[0]; page1.UnreadChats != 1 || top.Event.ID != chatPlan || top.UnreadCount != 1 || top.LastMessage.Body != "See you at 6" ||
		top.LastMessage.Sequence != "3" || !top.LastMessage.FromHost || top.LastMessage.FromYou || top.LastMessage.SenderName != "Zara" {
		t.Fatalf("ali's chats: %+v", page1)
	}
	if page := chats(zara); page.UnreadChats != 0 || !page.Chats[0].LastMessage.FromYou {
		t.Fatalf("writing reads what came before: %+v", page)
	}
	must(send(hamza, "PUT", "participation", chatPlan, ""))
	if page := chats(hamza); page.UnreadChats != 0 {
		t.Fatalf("messages from before joining are not unread: %+v", page)
	}
	must(readChat(ali, chatPlan, `{"sequence":"99"}`))
	must(readChat(ali, chatPlan, `{"sequence":"1"}`))
	say(hamza, chatPlan, "Hi all")
	if page := chats(ali); page.Chats[0].UnreadCount != 1 || page.Chats[0].LastMessage.FromHost {
		t.Fatalf("reading never runs ahead or back: %+v", page)
	}
	if code := readChat(sara, chatPlan, `{"sequence":"1"}`); code != 403 {
		t.Fatalf("read a chat without joining: %d", code)
	}
	for _, body := range []string{`{}`, `{"sequence":1}`, `{"sequence":"-1"}`, `{"sequence":"1","user_id":"x"}`} {
		if code := readChat(ali, chatPlan, body); code != 400 {
			t.Fatalf("accepted %s: %d", body, code)
		}
	}
	if _, err = pool.Exec(ctx, "UPDATE events SET starts_at = now() - interval '6 days', ends_at = now() - interval '5 days' WHERE id = $1", chatPlan); err != nil || chats(ali).UnreadChats != 1 {
		t.Fatalf("a chat stays for a week: %v", err)
	}
	if _, err = pool.Exec(ctx, "UPDATE events SET starts_at = now() - interval '8 days', ends_at = now() - interval '7 days' WHERE id = $1", chatPlan); err != nil || chats(ali).UnreadChats != 0 {
		t.Fatalf("and then drops off: %v", err)
	}

	// Two full plans tell the same two people in opposite roles at once, without deadlocking.
	one, two := newPlan(ali, 3), newPlan(sara, 3)
	must(send(sara, "PUT", "participation", one, ""))
	must(send(ali, "PUT", "participation", two, ""))
	for range 40 {
		for _, method := range []string{"PUT", "DELETE"} {
			var wait sync.WaitGroup
			codes := make([]int, 2)
			wait.Add(2)
			go func() { defer wait.Done(); codes[0] = send(hamza, method, "participation", one, "") }()
			go func() { defer wait.Done(); codes[1] = send(zara, method, "participation", two, "") }()
			wait.Wait()
			if codes[0] != 204 || codes[1] != 204 {
				t.Fatalf("%s at once: %v", method, codes)
			}
		}
	}

	// Only you can listen to your happenings.
	mine := realtime.Target{Type: database.RealtimeTargetTypeUserHappenings, ID: ali}
	if err = as(ali).RealtimeAccess(ctx, mine, ali); err != nil {
		t.Fatal(err)
	}
	if err = as(ali).RealtimeAccess(ctx, mine, sara); !errors.Is(err, realtime.ErrForbidden) {
		t.Fatalf("someone else's happenings: %v", err)
	}
	if _, err = as(ali).RealtimeSnapshot(ctx, mine, sara, 0); !errors.Is(err, realtime.ErrForbidden) {
		t.Fatalf("someone else's snapshot: %v", err)
	}
	frame, err := as(ali).RealtimeSnapshot(ctx, mine, ali, 0)
	if err != nil || frame.Sequence != updates(ali, "").Sequence || string(frame.Payload) != "{}" {
		t.Fatalf("snapshot: %+v %v", frame, err)
	}
}
