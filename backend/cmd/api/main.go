package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"joinme/backend/internal/realtime"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/robfig/cron/v3"
	"joinme/backend/internal/activities"
	"joinme/backend/internal/auth"
	"joinme/backend/internal/database"
	"joinme/backend/internal/events"
	"joinme/backend/internal/geography"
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
	geographyHandler := geography.Handler{Queries: database.New(pool)}
	// At most two new events per person per Lahore day.
	eventHandler := events.Handler{Queries: database.New(pool), Pool: pool, DailyEventLimit: 2}
	authHandler := auth.Handler{Queries: database.New(pool), Pool: pool, Sender: emailSender(), Secret: codeSecret()}
	// Google and Apple sign-in are off until their client IDs are configured.
	if clientIDs := splitList(os.Getenv("GOOGLE_CLIENT_IDS")); len(clientIDs) > 0 {
		authHandler.VerifyGoogle = auth.NewGoogleVerifier(clientIDs)
	}
	if clientIDs := splitList(os.Getenv("APPLE_CLIENT_IDS")); len(clientIDs) > 0 {
		authHandler.VerifyApple = auth.NewAppleVerifier(clientIDs)
	}

	runtimeContext, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Background jobs (River, kept in Postgres). Its tables are always created;
	// the schedule only runs with JOBS_ENABLED=true, which deployment turns on.
	// Until then run a job by hand, for example `make osm-places`.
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
		// Every Tuesday at 3am Lahore time.
		weekly, err := cron.ParseStandard("CRON_TZ=Asia/Karachi 0 3 * * 2")
		if err != nil {
			log.Fatalf("parse OSM places schedule: %v", err)
		}
		jobs, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
			Queues:  map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 2}},
			Workers: workers,
			PeriodicJobs: []*river.PeriodicJob{river.NewPeriodicJob(weekly,
				func() (river.JobArgs, *river.InsertOpts) { return osmplaces.SyncArgs{}, nil }, nil)},
		})
		if err != nil {
			log.Fatalf("set up jobs: %v", err)
		}
		if err = jobs.Start(runtimeContext); err != nil {
			log.Fatalf("start jobs: %v", err)
		}
		defer jobs.Stop(context.Background())
		log.Print("Background jobs running: OSM places every Tuesday at 3am")
	}
	live := realtime.NewServer(pool)
	live.Authorize = eventHandler.RealtimeAccess
	live.Snapshot = eventHandler.RealtimeSnapshot
	live.RelatedTargets = eventHandler.RealtimeRelatedTargets
	// Realtime routes sit behind auth.Require, so the viewer is always signed in here.
	live.Viewer = func(ctx context.Context) (pgtype.UUID, error) {
		viewer := auth.UserID(ctx)
		if !viewer.Valid {
			return pgtype.UUID{}, fmt.Errorf("not signed in")
		}
		return viewer, nil
	}
	liveDone := make(chan struct{})
	go func() { defer close(liveDone); live.Run(runtimeContext) }()
	userHandler := users.Handler{Queries: database.New(pool)}
	activityHandler := activities.Handler{Queries: database.New(pool)}
	// Everything except health and the sign-in endpoints needs a signed-in user.
	mux := http.NewServeMux()
	mux.HandleFunc("POST /activities", activityHandler.Ingest)
	mux.HandleFunc("GET /ws", live.WebSocket)
	mux.HandleFunc("GET /realtime", live.LongPoll)
	mux.HandleFunc("GET /me", userHandler.Me)
	mux.HandleFunc("GET /me/activity", userHandler.Activity)
	mux.HandleFunc("PUT /me/event-goal", userHandler.EventGoal)
	mux.HandleFunc("PATCH /me", userHandler.Me)
	mux.HandleFunc("GET /cities/{city}/districts", geographyHandler.ListCityDistricts)
	mux.HandleFunc("GET /cities/{city}/districts/{district}/places", geographyHandler.ListDistrictPlaces)
	mux.HandleFunc("GET /cities/{city}/districts/{district}/places/{place}", geographyHandler.GetPlace)
	mux.HandleFunc("GET /cities/{city}/places", geographyHandler.ListPickerPlaces)
	mux.HandleFunc("GET /cities/{city}/places/search", geographyHandler.SearchPlaces)
	mux.HandleFunc("GET /cities/{city}/places/nearby", geographyHandler.PlacesNear)
	mux.HandleFunc("GET /me/events", eventHandler.ListUserEvents)
	mux.HandleFunc("PUT /events/{id}/cancellation", eventHandler.CancelEvent)
	mux.HandleFunc("POST /events", eventHandler.CreateEvent)
	mux.HandleFunc("GET /events/{id}", eventHandler.GetEvent)
	mux.HandleFunc("GET /events/{id}/signup-insights", eventHandler.SignupInsights)
	mux.HandleFunc("PATCH /events/{id}", eventHandler.UpdateEvent)
	mux.HandleFunc("GET /events/{id}/messages", eventHandler.Messages)
	mux.HandleFunc("POST /events/{id}/messages", eventHandler.Messages)
	mux.HandleFunc("PUT /events/{id}/participation", eventHandler.ChangeParticipation)
	mux.HandleFunc("DELETE /events/{id}/participation", eventHandler.ChangeParticipation)

	public := http.NewServeMux()
	public.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	public.HandleFunc("POST /auth/signup", authHandler.Signup)
	public.HandleFunc("POST /auth/verify-email/code", authHandler.ResendVerification)
	public.HandleFunc("POST /auth/verify-email", authHandler.VerifyEmail)
	public.HandleFunc("POST /auth/login", authHandler.Login)
	public.HandleFunc("POST /auth/password-reset/code", authHandler.RequestPasswordReset)
	public.HandleFunc("POST /auth/password-reset", authHandler.ResetPassword)
	public.HandleFunc("POST /auth/google", authHandler.SignInWithGoogle)
	public.HandleFunc("POST /auth/apple", authHandler.SignInWithApple)
	public.HandleFunc("POST /auth/logout", authHandler.Logout)
	public.Handle("/", auth.Require(database.New(pool), mux))

	server := &http.Server{Addr: ":" + port, Handler: public, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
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

// emailSender emails sign-in codes through Resend when RESEND_API_KEY is set. Without it,
// codes are printed to this log, which is only safe on a development machine.
func emailSender() auth.Sender {
	key := os.Getenv("RESEND_API_KEY")
	if key == "" {
		log.Print("RESEND_API_KEY is not set: sign-in codes will be printed to this log (development only)")
		return auth.LogSender{}
	}
	from := os.Getenv("AUTH_EMAIL_FROM")
	if from == "" {
		log.Fatal("AUTH_EMAIL_FROM is required with RESEND_API_KEY, e.g. Join Me <login@yourdomain.com>")
	}
	return auth.ResendSender{APIKey: key, From: from}
}

// splitList reads a comma-separated setting such as GOOGLE_CLIENT_IDS.
func splitList(value string) []string {
	var items []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// codeSecret keys the stored sign-in codes. Without AUTH_SECRET a random one is used, so
// codes sent before a restart stop working; sessions are unaffected.
func codeSecret() []byte {
	if secret := os.Getenv("AUTH_SECRET"); secret != "" {
		return []byte(secret)
	}
	log.Print("AUTH_SECRET is not set: using a random secret until the API restarts")
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		log.Fatalf("generate auth secret: %v", err)
	}
	return secret
}
