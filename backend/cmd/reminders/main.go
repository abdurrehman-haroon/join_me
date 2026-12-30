// Command reminders sends the reminders that are due now, once. The API does this every
// half hour when JOBS_ENABLED=true; run it by hand where jobs are off.
package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"joinme/backend/internal/events"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("connect database: %v", err)
	}
	defer pool.Close()
	sent, err := events.SendDueReminders(ctx, pool, time.Now())
	if err != nil {
		log.Fatalf("send reminders: %v", err)
	}
	log.Printf("Reminders sent for %d plans", sent)
}
