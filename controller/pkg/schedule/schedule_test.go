// pkg/schedule/schedule_test.go
//
// Unit tests for the schedule-based scaling window logic.
// All tests use fixed reference times to avoid flakiness.

package schedule

import (
	"testing"
	"time"
)

func TestInScaleDownWindow_WeekdayEvening(t *testing.T) {
	// Scenario: scale down at 8pm, scale up at 8am.
	// Current time: Tuesday 9pm → should be in scale-down window.
	scaleDownCron := "0 20 * * 1-5" // weekdays at 8pm
	scaleUpCron := "0 8 * * 1-5"   // weekdays at 8am

	// We can't freeze time with the real clock, so we test the helper directly.
	// Tuesday 2024-01-09 21:00 UTC
	now := time.Date(2024, 1, 9, 21, 0, 0, 0, time.UTC)

	inWindow, err := inScaleDownWindowAt(scaleDownCron, scaleUpCron, "UTC", now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !inWindow {
		t.Error("expected to be in scale-down window at 9pm on a weekday")
	}
}

func TestInScaleDownWindow_WeekdayMorning(t *testing.T) {
	// Current time: Tuesday 10am → should NOT be in scale-down window.
	scaleDownCron := "0 20 * * 1-5"
	scaleUpCron := "0 8 * * 1-5"

	// Tuesday 2024-01-09 10:00 UTC
	now := time.Date(2024, 1, 9, 10, 0, 0, 0, time.UTC)

	inWindow, err := inScaleDownWindowAt(scaleDownCron, scaleUpCron, "UTC", now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if inWindow {
		t.Error("expected NOT to be in scale-down window at 10am on a weekday")
	}
}

func TestInScaleDownWindow_Weekend(t *testing.T) {
	// Scale down Friday 8pm, scale up Monday 8am.
	// Current time: Saturday noon → should be in scale-down window.
	scaleDownCron := "0 20 * * 5" // Friday at 8pm
	scaleUpCron := "0 8 * * 1"   // Monday at 8am

	// Saturday 2024-01-13 12:00 UTC
	now := time.Date(2024, 1, 13, 12, 0, 0, 0, time.UTC)

	inWindow, err := inScaleDownWindowAt(scaleDownCron, scaleUpCron, "UTC", now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !inWindow {
		t.Error("expected to be in scale-down window on Saturday at noon")
	}
}

func TestInScaleDownWindow_InvalidCron(t *testing.T) {
	_, err := InScaleDownWindow("not a cron", "0 8 * * 1-5", "UTC")
	if err == nil {
		t.Error("expected error for invalid scaleDownCron")
	}
}

func TestInScaleDownWindow_InvalidTimezone(t *testing.T) {
	_, err := InScaleDownWindow("0 20 * * 1-5", "0 8 * * 1-5", "Mars/Olympus_Mons")
	if err == nil {
		t.Error("expected error for invalid timezone")
	}
}

func TestInScaleDownWindow_EmptyTimezone(t *testing.T) {
	// Empty timezone should fall back to UTC without error.
	_, err := InScaleDownWindow("0 20 * * 1-5", "0 8 * * 1-5", "")
	if err != nil {
		t.Errorf("expected no error for empty timezone, got: %v", err)
	}
}

// inScaleDownWindowAt is a testable version of InScaleDownWindow that accepts
// an explicit reference time instead of time.Now().
// Exported as a package-level function for testability — the production path
// calls InScaleDownWindow which uses time.Now().
func inScaleDownWindowAt(scaleDownCron, scaleUpCron, timezone string, now time.Time) (bool, error) {
	loc, err := loadLocation(timezone)
	if err != nil {
		return false, err
	}

	parser := newCronParser()

	downSchedule, err := parser.Parse(scaleDownCron)
	if err != nil {
		return false, err
	}

	upSchedule, err := parser.Parse(scaleUpCron)
	if err != nil {
		return false, err
	}

	nowInLoc := now.In(loc)
	lastDown := lastFiring(downSchedule, nowInLoc, 7*24*time.Hour)
	lastUp := lastFiring(upSchedule, nowInLoc, 7*24*time.Hour)

	if lastDown.IsZero() {
		return false, nil
	}
	if lastUp.IsZero() {
		return true, nil
	}
	return lastDown.After(lastUp), nil
}
