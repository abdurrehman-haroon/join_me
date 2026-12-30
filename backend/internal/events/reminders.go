package events

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"joinme/backend/internal/database"
)

// The reminder job runs at :00 and :30, so every reminder is due on one of those.
const reminderTick = 30 * time.Minute

// Lahore time. Pakistan has not moved its clocks since 2009.
var lahore = time.FixedZone("PKT", 5*60*60)

// Hosts are asked about doing it again at this hour in Lahore.
const repeatQuestionHour = 11

// Suggestions for a host whose plan is still empty, used in this order and then again.
// The last reminder always says last_call.
var sharingTips = []database.SharingTip{
	database.SharingTipWhatsapp, database.SharingTipFamily, database.SharingTipBringOneMore,
	database.SharingTipGroupChat, database.SharingTipClearerTitle,
}

type reminderStep struct {
	before time.Duration
	due    time.Time
	tip    database.SharingTip
}

// reminderSteps halves the time from now to the start for as long as more than an hour is
// left, then adds one last step an hour before. A plan a day away gets 12, 6, 3, 1.5 and
// 1 hours; one less than an hour away gets none.
func reminderSteps(now, startsAt time.Time) []reminderStep {
	lead := startsAt.Sub(now)
	if lead < time.Hour {
		return nil
	}
	gaps := []time.Duration{}
	for gap := lead / 2; gap > time.Hour; gap /= 2 {
		gaps = append(gaps, gap)
	}
	gaps = append(gaps, time.Hour)

	steps := []reminderStep{}
	for _, gap := range gaps {
		due := startsAt.Add(-gap).Truncate(reminderTick)
		if !due.After(now) {
			due = now.Truncate(reminderTick).Add(reminderTick)
		}
		// Two steps on one tick would arrive together, so the later one replaces the earlier.
		if last := len(steps) - 1; last >= 0 && steps[last].due.Equal(due) {
			steps = steps[:last]
		}
		steps = append(steps, reminderStep{before: gap, due: due, tip: sharingTips[len(steps)%len(sharingTips)]})
	}
	steps[len(steps)-1].tip = database.SharingTipLastCall
	return steps
}

// repeatQuestionAt is the first 11am in Lahore after a plan ends.
func repeatQuestionAt(endsAt time.Time) time.Time {
	local := endsAt.In(lahore)
	due := time.Date(local.Year(), local.Month(), local.Day(), repeatQuestionHour, 0, 0, 0, lahore)
	if !due.After(endsAt) {
		due = due.AddDate(0, 0, 1)
	}
	return due
}

// scheduleRepeatQuestion replaces the plan's unsent "do it again?" with one for this end.
func scheduleRepeatQuestion(ctx context.Context, queries *database.Queries, eventID pgtype.UUID, endsAt time.Time) error {
	if err := dropReminders(ctx, queries, eventID, database.ReminderKindEventEnded); err != nil {
		return err
	}
	if err := queries.CreateReminder(ctx, database.CreateReminderParams{
		SubjectType: database.HappeningSubjectTypeEvent, SubjectID: eventID, Kind: database.ReminderKindEventEnded,
		DueAt: pgtype.Timestamptz{Time: repeatQuestionAt(endsAt), Valid: true},
	}); err != nil {
		return fmt.Errorf("schedule repeat question: %w", err)
	}
	return nil
}

// scheduleReminders replaces the countdown reminders still to be sent for a plan.
func scheduleReminders(ctx context.Context, queries *database.Queries, eventID pgtype.UUID, now, startsAt time.Time) error {
	if err := dropReminders(ctx, queries, eventID, database.ReminderKindEventStarting); err != nil {
		return err
	}
	for _, step := range reminderSteps(now, startsAt) {
		if err := queries.CreateReminder(ctx, database.CreateReminderParams{
			SubjectType: database.HappeningSubjectTypeEvent, SubjectID: eventID, Kind: database.ReminderKindEventStarting,
			MinutesBefore: pgtype.Int4{Int32: int32(step.before.Round(time.Minute) / time.Minute), Valid: true},
			Tip:           database.NullSharingTip{SharingTip: step.tip, Valid: true},
			DueAt:         pgtype.Timestamptz{Time: step.due, Valid: true},
		}); err != nil {
			return fmt.Errorf("schedule reminder: %w", err)
		}
	}
	return nil
}

func dropReminders(ctx context.Context, queries *database.Queries, eventID pgtype.UUID, kinds ...database.ReminderKind) error {
	names := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		names = append(names, string(kind))
	}
	if err := queries.DeleteUnsentReminders(ctx, database.DeleteUnsentRemindersParams{
		SubjectType: database.HappeningSubjectTypeEvent, SubjectID: eventID, Kinds: names,
	}); err != nil {
		return fmt.Errorf("drop unsent reminders: %w", err)
	}
	return nil
}

// SendDueReminders sends at most one reminder for each plan with any due. One plan failing
// does not hold up the others; it stays due, so the next run tries it again.
func SendDueReminders(ctx context.Context, pool *pgxpool.Pool, now time.Time) (int, error) {
	// A minute's grace, so a clock slightly behind the schedule does not skip a whole tick.
	dueBy := pgtype.Timestamptz{Time: now.Add(time.Minute), Valid: true}
	eventIDs, err := database.New(pool).ListEventsWithDueReminders(ctx, dueBy)
	if err != nil {
		return 0, fmt.Errorf("list due reminders: %w", err)
	}
	sent := 0
	var failures error
	for _, eventID := range eventIDs {
		told, err := sendDueReminder(ctx, pool, eventID, now, dueBy)
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("remind about event %s: %w", eventID.String(), err))
		}
		if told {
			sent++
		}
	}
	return sent, failures
}

func sendDueReminder(ctx context.Context, pool *pgxpool.Pool, eventID pgtype.UUID, now time.Time, dueBy pgtype.Timestamptz) (bool, error) {
	transaction, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer transaction.Rollback(ctx)
	queries := database.New(pool).WithTx(transaction)
	// The lock joins, edits and cancellations take, so what is sent is true when it is sent.
	event, err := queries.LockEventForParticipation(ctx, eventID)
	if err != nil {
		return false, fmt.Errorf("lock event: %w", err)
	}
	status, err := queries.GetEventStatusSlug(ctx, event.StatusID)
	if err != nil {
		return false, fmt.Errorf("read status: %w", err)
	}
	if status == "cancelled" {
		if err = dropReminders(ctx, queries, eventID, database.ReminderKindEventStarting, database.ReminderKindEventEnded); err != nil {
			return false, err
		}
		return false, transaction.Commit(ctx)
	}
	// Until it starts, count down to it; afterwards only the repeat question is left.
	kind := database.ReminderKindEventStarting
	if status != "scheduled" || !event.StartsAt.Time.After(now) {
		kind = database.ReminderKindEventEnded
		if err = dropReminders(ctx, queries, eventID, database.ReminderKindEventStarting); err != nil {
			return false, err
		}
	}
	reminderID, err := queries.TakeDueReminder(ctx, database.TakeDueReminderParams{EventID: eventID, Kind: kind, DueBy: dueBy})
	if errors.Is(err, pgx.ErrNoRows) {
		// Sent or rescheduled since the list was read, or nothing left but the countdown.
		return false, transaction.Commit(ctx)
	}
	if err != nil {
		return false, fmt.Errorf("take reminder: %w", err)
	}
	told := true
	if kind == database.ReminderKindEventEnded {
		told, err = recordRepeatQuestion(ctx, queries, eventID, event.HostID, reminderID)
	} else {
		err = recordReminderHappenings(ctx, queries, eventID, event.HostID, reminderID)
	}
	if err != nil {
		return false, err
	}
	return told, transaction.Commit(ctx)
}

// SendRemindersArgs is the half-hourly reminder job.
type SendRemindersArgs struct{}

func (SendRemindersArgs) Kind() string { return "send_reminders" }

// InsertOpts: a failed run is not retried early, because the next one picks up what is due.
func (SendRemindersArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 1} }

type SendRemindersWorker struct {
	river.WorkerDefaults[SendRemindersArgs]
	Pool *pgxpool.Pool
}

func (worker *SendRemindersWorker) Work(ctx context.Context, _ *river.Job[SendRemindersArgs]) error {
	sent, err := SendDueReminders(ctx, worker.Pool, time.Now())
	if sent > 0 {
		log.Printf("Reminders sent for %d plans", sent)
	}
	return err
}

// HideOldArgs is the daily job that takes updates older than 30 days out of the app.
// The rows are kept.
type HideOldArgs struct{}

func (HideOldArgs) Kind() string { return "hide_old_happenings" }

type HideOldWorker struct {
	river.WorkerDefaults[HideOldArgs]
	Pool *pgxpool.Pool
}

func (worker *HideOldWorker) Work(ctx context.Context, _ *river.Job[HideOldArgs]) error {
	return HideOldHappenings(ctx, worker.Pool, time.Now())
}

func HideOldHappenings(ctx context.Context, pool *pgxpool.Pool, now time.Time) error {
	hidden, err := database.New(pool).HideOldHappenings(ctx, pgtype.Timestamptz{Time: now.AddDate(0, 0, -30), Valid: true})
	if err != nil {
		return fmt.Errorf("hide old happenings: %w", err)
	}
	log.Printf("Hid %d happenings older than 30 days", hidden)
	return nil
}
