// pkg/schedule/schedule.go
//
// InScaleDownWindow evaluates whether the current time falls inside a
// schedule-based scale-down window, given a scaleDown cron and scaleUp cron.
//
// The model is simple:
//   - The scaleDownCron fires at the moment we want replicas → 0
//   - The scaleUpCron fires at the moment we want replicas restored
//   - If the most recent relevant event was the scale-down, we're "in" the window
//
// Both crons are evaluated in the specified IANA timezone (e.g. "America/New_York").
// Falls back to UTC if the timezone is empty or invalid.

package schedule

import (
	"fmt"
	"time"

	"github.com/robfig/cron/v3"
)

// InScaleDownWindow returns true if the current moment is inside a scale-down
// window defined by the given cron expressions.
//
// Example:
//
//	scaleDownCron = "0 20 * * 1-5"  → weekdays at 8pm
//	scaleUpCron   = "0 8  * * 1-5"  → weekdays at 8am
//
// At 9pm on a Tuesday → returns true (we're between 8pm down and 8am up)
// At 10am on a Tuesday → returns false (we're between 8am up and 8pm down)
// newCronParser returns a configured cron parser that accepts standard 5-field
// expressions (minute hour dom month dow). Extracted so tests can reuse it.
func newCronParser() cron.Parser {
	return cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
}

func InScaleDownWindow(scaleDownCron, scaleUpCron, timezone string) (bool, error) {
	loc, err := loadLocation(timezone)
	if err != nil {
		return false, fmt.Errorf("invalid timezone %q: %w", timezone, err)
	}

	parser := newCronParser()

	downSchedule, err := parser.Parse(scaleDownCron)
	if err != nil {
		return false, fmt.Errorf("invalid scaleDownCron %q: %w", scaleDownCron, err)
	}

	upSchedule, err := parser.Parse(scaleUpCron)
	if err != nil {
		return false, fmt.Errorf("invalid scaleUpCron %q: %w", scaleUpCron, err)
	}

	now := time.Now().In(loc)

	// Find the most recent past firing of each schedule.
	// We look back up to 7 days to handle weekly-only schedules.
	lastDown := lastFiring(downSchedule, now, 7*24*time.Hour)
	lastUp := lastFiring(upSchedule, now, 7*24*time.Hour)

	if lastDown.IsZero() {
		// Scale-down cron has never fired in the last 7 days → not in window.
		return false, nil
	}

	if lastUp.IsZero() {
		// Scale-up cron has never fired but scale-down has → assume in window.
		return true, nil
	}

	// We're in the scale-down window if the most recent relevant event was
	// a scale-down (i.e., lastDown is more recent than lastUp).
	return lastDown.After(lastUp), nil
}

// lastFiring returns the most recent time a cron schedule fired before `now`,
// searching backwards by `lookback` duration. Returns zero time if not found.
func lastFiring(schedule cron.Schedule, now time.Time, lookback time.Duration) time.Time {
	// The robfig/cron library only offers Next(), not Prev().
	// We approximate Prev() by iterating forward from (now - lookback)
	// and keeping track of the last firing before now.
	start := now.Add(-lookback)

	var last time.Time
	t := start
	for {
		next := schedule.Next(t)
		if next.IsZero() || next.After(now) {
			break
		}
		last = next
		t = next
	}
	return last
}

// loadLocation parses an IANA timezone string, falling back to UTC.
func loadLocation(tz string) (*time.Location, error) {
	if tz == "" {
		return time.UTC, nil
	}
	return time.LoadLocation(tz)
}
