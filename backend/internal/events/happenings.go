package events

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"joinme/backend/internal/database"
)

// What each change to a plan tells people. These run in the change's own transaction,
// after the event row is locked and after the change is written. The person who made
// the change is never told about it. recordEventUpdate wakes the live sender.

func recordJoinHappenings(ctx context.Context, queries *database.Queries, eventID, hostID, joinerID pgtype.UUID, planIsFull bool) error {
	if err := queries.LockHappeningStreams(ctx, eventID); err != nil {
		return fmt.Errorf("lock happening streams: %w", err)
	}
	// Somebody is in now.
	if err := hideHappenings(ctx, queries, eventID, database.HappeningKindNobodyIn); err != nil {
		return err
	}
	if err := queries.RecordHappening(ctx, database.RecordHappeningParams{
		UserIds: []pgtype.UUID{hostID}, SubjectType: database.HappeningSubjectTypeEvent, SubjectID: eventID,
		Kind: database.HappeningKindJoined, ActorID: joinerID,
	}); err != nil {
		return fmt.Errorf("tell host about join: %w", err)
	}
	if !planIsFull {
		return nil
	}
	return tellEveryoneElse(ctx, queries, joinerID, database.RecordHappeningParams{SubjectID: eventID, Kind: database.HappeningKindFull})
}

func recordLeaveHappenings(ctx context.Context, queries *database.Queries, eventID, hostID, leaverID pgtype.UUID) error {
	if err := queries.LockHappeningStreams(ctx, eventID); err != nil {
		return fmt.Errorf("lock happening streams: %w", err)
	}
	if err := hideHappenings(ctx, queries, eventID, database.HappeningKindFull); err != nil {
		return err
	}
	if err := queries.RecordHappening(ctx, database.RecordHappeningParams{
		UserIds: []pgtype.UUID{hostID}, SubjectType: database.HappeningSubjectTypeEvent, SubjectID: eventID,
		Kind: database.HappeningKindLeft, ActorID: leaverID,
	}); err != nil {
		return fmt.Errorf("tell host about leave: %w", err)
	}
	return nil
}

func recordEditHappenings(ctx context.Context, queries *database.Queries, eventID, hostID pgtype.UUID, startsBefore, startsAfter time.Time, hasOpenSpots bool) error {
	if err := queries.LockHappeningStreams(ctx, eventID); err != nil {
		return fmt.Errorf("lock happening streams: %w", err)
	}
	if hasOpenSpots {
		if err := hideHappenings(ctx, queries, eventID, database.HappeningKindFull); err != nil {
			return err
		}
	}
	if startsBefore.Equal(startsAfter) {
		return nil
	}
	// Reminders start over from the new time.
	if err := hideHappenings(ctx, queries, eventID, database.HappeningKindNobodyIn, database.HappeningKindStartsSoon); err != nil {
		return err
	}
	if err := scheduleReminders(ctx, queries, eventID, time.Now(), startsAfter); err != nil {
		return err
	}
	return tellEveryoneElse(ctx, queries, hostID, database.RecordHappeningParams{
		SubjectID: eventID, Kind: database.HappeningKindChanged,
		StartsAtBefore: pgtype.Timestamptz{Time: startsBefore, Valid: true},
		StartsAtAfter:  pgtype.Timestamptz{Time: startsAfter, Valid: true},
	})
}

func recordCancelHappenings(ctx context.Context, queries *database.Queries, eventID, hostID pgtype.UUID) error {
	if err := queries.LockHappeningStreams(ctx, eventID); err != nil {
		return fmt.Errorf("lock happening streams: %w", err)
	}
	if err := dropReminders(ctx, queries, eventID, database.ReminderKindEventStarting, database.ReminderKindEventEnded); err != nil {
		return err
	}
	// None of these matter once the plan is off.
	if err := hideHappenings(ctx, queries, eventID, database.HappeningKindFull, database.HappeningKindChanged,
		database.HappeningKindNobodyIn, database.HappeningKindStartsSoon, database.HappeningKindRepeated); err != nil {
		return err
	}
	return tellEveryoneElse(ctx, queries, hostID, database.RecordHappeningParams{SubjectID: eventID, Kind: database.HappeningKindCancelled})
}

// recordRepeatHappenings settles the old plan's "do it again?" and, when asked to, tells
// everyone who was in it about the new one. It returns how many people were told.
func recordRepeatHappenings(ctx context.Context, queries *database.Queries, oldEventID, newEventID, hostID pgtype.UUID, tellPeople bool) (int, error) {
	if err := queries.LockHappeningStreams(ctx, oldEventID); err != nil {
		return 0, fmt.Errorf("lock happening streams: %w", err)
	}
	if err := dropReminders(ctx, queries, oldEventID, database.ReminderKindEventEnded); err != nil {
		return 0, err
	}
	if err := hideHappenings(ctx, queries, oldEventID, database.HappeningKindDoItAgain); err != nil {
		return 0, err
	}
	if !tellPeople {
		return 0, nil
	}
	people, err := queries.ListOtherParticipants(ctx, database.ListOtherParticipantsParams{EventID: oldEventID, UserID: hostID})
	if err != nil {
		return 0, fmt.Errorf("list last time's people: %w", err)
	}
	if len(people) == 0 {
		return 0, nil
	}
	if err = queries.RecordHappening(ctx, database.RecordHappeningParams{
		UserIds: people, SubjectType: database.HappeningSubjectTypeEvent, SubjectID: newEventID, Kind: database.HappeningKindRepeated,
	}); err != nil {
		return 0, fmt.Errorf("tell last time's people: %w", err)
	}
	return len(people), nil
}

// recordRepeatQuestion asks the host, the morning after, about doing it again. It returns
// false without asking when nobody else was in the plan.
func recordRepeatQuestion(ctx context.Context, queries *database.Queries, eventID, hostID, reminderID pgtype.UUID) (bool, error) {
	if err := queries.LockHappeningStreams(ctx, eventID); err != nil {
		return false, fmt.Errorf("lock happening streams: %w", err)
	}
	if err := hideHappenings(ctx, queries, eventID, database.HappeningKindNobodyIn, database.HappeningKindStartsSoon); err != nil {
		return false, err
	}
	joined, err := queries.ListOtherParticipants(ctx, database.ListOtherParticipantsParams{EventID: eventID, UserID: hostID})
	if err != nil {
		return false, fmt.Errorf("list who came: %w", err)
	}
	if len(joined) == 0 {
		return false, nil
	}
	if err = queries.RecordHappening(ctx, database.RecordHappeningParams{
		UserIds: []pgtype.UUID{hostID}, SubjectType: database.HappeningSubjectTypeEvent, SubjectID: eventID,
		Kind: database.HappeningKindDoItAgain, ReminderID: reminderID,
	}); err != nil {
		return false, fmt.Errorf("ask about doing it again: %w", err)
	}
	return true, nil
}

// recordReminderHappenings sends one reminder in place of the one before it. While nobody
// has joined only the host hears, with a tip; otherwise everyone in the plan does.
func recordReminderHappenings(ctx context.Context, queries *database.Queries, eventID, hostID, reminderID pgtype.UUID) error {
	if err := queries.LockHappeningStreams(ctx, eventID); err != nil {
		return fmt.Errorf("lock happening streams: %w", err)
	}
	if err := hideHappenings(ctx, queries, eventID, database.HappeningKindNobodyIn, database.HappeningKindStartsSoon); err != nil {
		return err
	}
	joined, err := queries.ListOtherParticipants(ctx, database.ListOtherParticipantsParams{EventID: eventID, UserID: hostID})
	if err != nil {
		return fmt.Errorf("list people to remind: %w", err)
	}
	kind := database.HappeningKindStartsSoon
	if len(joined) == 0 {
		kind = database.HappeningKindNobodyIn
	}
	if err = queries.RecordHappening(ctx, database.RecordHappeningParams{
		UserIds: append(joined, hostID), SubjectType: database.HappeningSubjectTypeEvent, SubjectID: eventID,
		Kind: kind, ReminderID: reminderID,
	}); err != nil {
		return fmt.Errorf("tell people %s: %w", kind, err)
	}
	return nil
}

// recordMessageNudge tells everyone else in the chat to look at their chats again. The
// sender has read everything up to their own message.
func recordMessageNudge(ctx context.Context, queries *database.Queries, eventID, senderID pgtype.UUID, sequence int64) error {
	if _, err := queries.MarkChatRead(ctx, database.MarkChatReadParams{EventID: eventID, UserID: senderID, Sequence: sequence}); err != nil {
		return fmt.Errorf("mark own message read: %w", err)
	}
	if err := queries.LockHappeningStreams(ctx, eventID); err != nil {
		return fmt.Errorf("lock happening streams: %w", err)
	}
	if err := queries.NudgeAboutMessage(ctx, database.NudgeAboutMessageParams{EventID: eventID, SenderID: senderID}); err != nil {
		return fmt.Errorf("nudge about message: %w", err)
	}
	return nil
}

// tellEveryoneElse records one happening for everyone in the plan except one person.
func tellEveryoneElse(ctx context.Context, queries *database.Queries, exceptUserID pgtype.UUID, happening database.RecordHappeningParams) error {
	recipients, err := queries.ListOtherParticipants(ctx, database.ListOtherParticipantsParams{EventID: happening.SubjectID, UserID: exceptUserID})
	if err != nil {
		return fmt.Errorf("list people to tell: %w", err)
	}
	if len(recipients) == 0 {
		return nil
	}
	happening.UserIds = recipients
	happening.SubjectType = database.HappeningSubjectTypeEvent
	if err = queries.RecordHappening(ctx, happening); err != nil {
		return fmt.Errorf("tell people %s: %w", happening.Kind, err)
	}
	return nil
}

func hideHappenings(ctx context.Context, queries *database.Queries, eventID pgtype.UUID, kinds ...database.HappeningKind) error {
	names := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		names = append(names, string(kind))
	}
	if err := queries.HideHappenings(ctx, database.HideHappeningsParams{
		SubjectType: database.HappeningSubjectTypeEvent, SubjectID: eventID, Kinds: names,
	}); err != nil {
		return fmt.Errorf("hide outdated happenings: %w", err)
	}
	return nil
}
