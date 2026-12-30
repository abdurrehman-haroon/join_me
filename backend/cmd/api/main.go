package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"joinme/backend/internal/realtime"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/robfig/cron/v3"
	"joinme/backend/internal/activities"
	"joinme/backend/internal/database"
	"joinme/backend/internal/events"
	"joinme/backend/internal/geography"
	"joinme/backend/internal/happenings"
	"joinme/backend/internal/osmplaces"
	"joinme/backend/internal/users"
	"joinme/backend/migrations"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL is required; see backend/README.md")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		log.Fatalf("connect database: %v", err)
	}
	defer pool.Close()
	if err = migrations.Apply(ctx, pool); err != nil {
		log.Fatalf("migrate database: %v", err)
	}
	demoUser := os.Getenv("DEMO_USER_ID")
	if demoUser == "" {
		demoUser = "20000000-0000-4000-8000-000000000001"
	}
	var demoUserID pgtype.UUID
	if err = demoUserID.Scan(demoUser); err != nil || !demoUserID.Valid {
		log.Fatal("DEMO_USER_ID must be a UUID")
	}
	geographyHandler := geography.Handler{Queries: database.New(pool), DemoUserID: demoUserID}
	// At most two new events per person per Lahore day.
	eventHandler := events.Handler{Queries: database.New(pool), DemoUserID: demoUserID, Pool: pool, DailyEventLimit: 2}

	runtimeContext, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Background jobs (River, kept in Postgres). Its tables are always created;
	// the schedule only runs with JOBS_ENABLED=true, which deployment turns on.
	// Until then run a job by hand: `make osm-places` or `make reminders`.
	riverMigrator, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		log.Fatalf("set up job migrations: %v", err)
	}
	if _, err = riverMigrator.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		log.Fatalf("migrate job tables: %v", err)
	}
	if os.Getenv("JOBS_ENABLED") == "true" {
		workers := river.NewWorkers()
		river.AddWorker(workers, &osmplaces.SyncWorker{Pool: pool})
		river.AddWorker(workers, &events.SendRemindersWorker{Pool: pool})
		river.AddWorker(workers, &events.HideOldWorker{Pool: pool})
		// Every Tuesday at 3am Lahore time.
		weekly, err := cron.ParseStandard("CRON_TZ=Asia/Karachi 0 3 * * 2")
		if err != nil {
			log.Fatalf("parse OSM places schedule: %v", err)
		}
		halfHourly, err := cron.ParseStandard("CRON_TZ=Asia/Karachi 0,30 * * * *")
		if err != nil {
			log.Fatalf("parse reminders schedule: %v", err)
		}
		// Every day at 4am Lahore time.
		daily, err := cron.ParseStandard("CRON_TZ=Asia/Karachi 0 4 * * *")
		if err != nil {
			log.Fatalf("parse old happenings schedule: %v", err)
		}
		jobs, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
			Queues:  map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 2}},
			Workers: workers,
			PeriodicJobs: []*river.PeriodicJob{
				river.NewPeriodicJob(weekly, func() (river.JobArgs, *river.InsertOpts) { return osmplaces.SyncArgs{}, nil }, nil),
				river.NewPeriodicJob(halfHourly, func() (river.JobArgs, *river.InsertOpts) { return events.SendRemindersArgs{}, nil }, nil),
				river.NewPeriodicJob(daily, func() (river.JobArgs, *river.InsertOpts) { return events.HideOldArgs{}, nil }, nil),
			},
		})
		if err != nil {
			log.Fatalf("set up jobs: %v", err)
		}
		if err = jobs.Start(runtimeContext); err != nil {
			log.Fatalf("start jobs: %v", err)
		}
		defer jobs.Stop(context.Background())
		log.Print("Background jobs running: OSM places every Tuesday at 3am, reminders every half hour, old happenings daily at 4am")
	}
	live := realtime.NewServer(pool)
	live.Authorize = eventHandler.RealtimeAccess
	live.Snapshot = eventHandler.RealtimeSnapshot
	live.RelatedTargets = eventHandler.RealtimeRelatedTargets
	live.Viewer = func(ctx context.Context) (pgtype.UUID, error) {
		exists, err := database.New(pool).DemoUserExists(ctx, demoUserID)
		if err != nil {
			return pgtype.UUID{}, err
		}
		if !exists {
			return pgtype.UUID{}, fmt.Errorf("configured demo identity missing")
		}
		return demoUserID, nil
	}
	liveDone := make(chan struct{})
	go func() { defer close(liveDone); live.Run(runtimeContext) }()
	userHandler := users.Handler{Queries: database.New(pool), DemoUserID: demoUserID}
	activityHandler := activities.Handler{Queries: database.New(pool), DemoUserID: demoUserID}
	happeningHandler := happenings.Handler{Queries: database.New(pool), DemoUserID: demoUserID}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /activities", activityHandler.Ingest)
	mux.HandleFunc("GET /ws", live.WebSocket)
	mux.HandleFunc("GET /realtime", live.LongPoll)
	mux.HandleFunc("GET /me", userHandler.Me)
	mux.HandleFunc("GET /me/activity", userHandler.Activity)
	mux.HandleFunc("PUT /me/event-goal", userHandler.EventGoal)
	mux.HandleFunc("PATCH /me", userHandler.Me)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /cities/{city}/districts", geographyHandler.ListCityDistricts)
	mux.HandleFunc("GET /cities/{city}/districts/{district}/places", geographyHandler.ListDistrictPlaces)
	mux.HandleFunc("GET /cities/{city}/districts/{district}/places/{place}", geographyHandler.GetPlace)
	mux.HandleFunc("GET /cities/{city}/places", geographyHandler.ListPickerPlaces)
	mux.HandleFunc("GET /cities/{city}/places/search", geographyHandler.SearchPlaces)
	mux.HandleFunc("GET /cities/{city}/places/nearby", geographyHandler.PlacesNear)
	mux.HandleFunc("GET /me/events", eventHandler.ListUserEvents)
	mux.HandleFunc("GET /me/happenings", happeningHandler.List)
	mux.HandleFunc("GET /me/chats", happeningHandler.Chats)
	mux.HandleFunc("PUT /events/{id}/chat-read", happeningHandler.ChatRead)
	mux.HandleFunc("PUT /me/happenings/seen", happeningHandler.Seen)
	mux.HandleFunc("PUT /me/happenings/read", happeningHandler.Read)
	mux.HandleFunc("PUT /events/{id}/cancellation", eventHandler.CancelEvent)
	mux.HandleFunc("POST /events", eventHandler.CreateEvent)
	mux.HandleFunc("GET /events/{id}", eventHandler.GetEvent)
	mux.HandleFunc("GET /events/{id}/signup-insights", eventHandler.SignupInsights)
	mux.HandleFunc("PATCH /events/{id}", eventHandler.UpdateEvent)
	mux.HandleFunc("GET /events/{id}/messages", eventHandler.Messages)
	mux.HandleFunc("POST /events/{id}/messages", eventHandler.Messages)
	mux.HandleFunc("PUT /events/{id}/participation", eventHandler.ChangeParticipation)
	mux.HandleFunc("DELETE /events/{id}/participation", eventHandler.ChangeParticipation)

	server := &http.Server{Addr: ":" + port, Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	log.Printf("API listening on :%s", port)
	go func() {
		<-runtimeContext.Done()
		shutdownContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdownContext)
	}()
	if err = server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("HTTP server: %v", err)
		stop()
	}
	stop()
	<-liveDone
}
