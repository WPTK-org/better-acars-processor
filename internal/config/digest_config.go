package config

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
)

// DigestConfig is a summary of what was received, sent on a schedule.
type DigestConfig struct {
	// How often a digest is sent: daily or weekly. Unset sends none. It counts the messages in the database, so Database must be Enabled, and RetentionDays unset or at least 2 for a daily one and 8 for a weekly one, a day more than it counts, as a week over an autumn clock change is 169 hours. A digest that was due while the program was not running is not sent.
	Schedule string `json:",omitempty" jsonschema:"enum=daily,enum=weekly"`
	// Time of day to send it, as HH:MM in the Timezone setting. Unset means 00:00.
	Time string `json:",omitempty" jsonschema:"example=08:00,default=00:00" default:"08:00"`
	// Day a weekly digest is sent. Unset means Monday.
	Weekday string `json:",omitempty" jsonschema:"enum=Monday,enum=Tuesday,enum=Wednesday,enum=Thursday,enum=Friday,enum=Saturday,enum=Sunday,default=Monday" default:"Monday"`
	// The receivers the digest goes to, under Send, set up as those of a step are. Its text is in ACARSProcessor.MessageText.
	// Left out of examples/config_all_options.yaml, where the steps show every receiver.
	Send receivers.ReceiverStep `json:",omitempty" yaml:"-"`
}

// checkDigest reports what cannot work about the digest. Its receivers are
// checked as those of a step are.
func checkDigest(c Config) (errs error) {
	d := c.Digest
	fail := func(format string, args ...any) {
		errs = errors.Join(errs, fmt.Errorf("digest: "+format, args...))
	}
	configured := slices.ContainsFunc(d.Send.Modules(), core.Receiver.Configured)
	if d.Schedule == "" {
		if configured {
			fail("Schedule is not set, use daily or weekly")
		}
		return errs
	}
	if d.Schedule != "daily" && d.Schedule != "weekly" {
		fail("Schedule %q is not daily or weekly", d.Schedule)
	}
	if _, err := time.Parse("15:04", d.Time); d.Time != "" && err != nil {
		fail("Time %q is not a time such as 08:00", d.Time)
	}
	if _, ok := weekdays[d.Weekday]; d.Weekday != "" && !ok {
		fail("Weekday %q is not a day such as Monday", d.Weekday)
	}
	if !configured {
		fail("Send has no configured receiver")
	}
	if d.Send.Forward.Configured() {
		fail("Forward passes on decoder lines, which a digest has none of")
	}
	database := c.ACARSProcessorSettings.Database
	if !database.Enabled {
		fail("Database must be Enabled, it is what is counted")
		return errs
	}
	// A day more than is counted: a week over an autumn clock change is 169
	// hours, and pruning goes by hours.
	need := 2
	if d.Schedule == "weekly" {
		need = 8
	}
	if days := core.KeptDays(database); days > 0 && days < need {
		fail("a %s digest needs %d days of messages, and only %d are kept: raise Database.RetentionDays", d.Schedule, need, days)
	}
	return errs
}

// dateAfter is the calendar date days after day's, at noon in UTC, where no
// date is out of reach of a clock change.
func dateAfter(day time.Time, days int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day()+days, 12, 0, 0, 0, time.UTC)
}

// runAt is the digest's time on date, in zone.
func (d DigestConfig) runAt(date time.Time, zone *time.Location) time.Time {
	// Loading the config checks Time; unset reads as midnight.
	clock, _ := time.Parse("15:04", d.Time)
	run := time.Date(date.Year(), date.Month(), date.Day(), clock.Hour(), clock.Minute(), 0, 0, zone)
	// A clock change can skip the time, and what comes back may then be on the
	// day before: take the time as far after the change.
	for wall := clock.Hour() + 1; run.Day() != date.Day() && wall < 48; wall++ {
		run = time.Date(date.Year(), date.Month(), date.Day(), wall, clock.Minute(), 0, 0, zone)
	}
	return run
}

// Next is the first time after after that a digest is due.
func (d DigestConfig) Next(after time.Time, zone *time.Location) time.Time {
	weekday, ok := weekdays[d.Weekday]
	if !ok {
		weekday = time.Monday
	}
	for days := 0; ; days++ {
		date := dateAfter(after.In(zone), days)
		run := d.runAt(date, zone)
		if run.After(after) && (d.Schedule != "weekly" || date.Weekday() == weekday) {
			return run
		}
	}
}

// Since is where the digest due at run starts counting: where the one before it
// stopped.
func (d DigestConfig) Since(run time.Time) time.Time {
	if d.Schedule == "weekly" {
		return d.runAt(dateAfter(run, -7), run.Location())
	}
	return d.runAt(dateAfter(run, -1), run.Location())
}

var weekdays = map[string]time.Weekday{
	"Monday": time.Monday, "Tuesday": time.Tuesday, "Wednesday": time.Wednesday, "Thursday": time.Thursday,
	"Friday": time.Friday, "Saturday": time.Saturday, "Sunday": time.Sunday,
}
