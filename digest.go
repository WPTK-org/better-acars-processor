package main

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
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
	// Left out of config_all_options.yaml, where the steps show every receiver.
	Send ReceiverStep `json:",omitempty" yaml:"-"`
}

// digestStep is the Delivery.Step of the digest; the steps count from 1.
const digestStep = 0

// stepName names a Delivery.Step in a takedown reference.
func stepName(step int) string {
	if step == digestStep {
		return "digest"
	}
	return strconv.Itoa(step)
}

// Most labels and tails a digest lists.
const digestTop = 5

var weekdays = map[string]time.Weekday{
	"Monday": time.Monday, "Tuesday": time.Tuesday, "Wednesday": time.Wednesday, "Thursday": time.Thursday,
	"Friday": time.Friday, "Saturday": time.Saturday, "Sunday": time.Sunday,
}

// checkDigest reports what cannot work about the digest. Its receivers are
// checked as those of a step are.
func checkDigest(c Config) (errs error) {
	d := c.Digest
	fail := func(format string, args ...any) {
		errs = errors.Join(errs, fmt.Errorf("digest: "+format, args...))
	}
	configured := slices.ContainsFunc(d.Send.modules(), Receiver.Configured)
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
	}
	// A day more than is counted: a week over an autumn clock change is 169
	// hours, and pruning goes by hours.
	need := 2
	if d.Schedule == "weekly" {
		need = 8
	}
	if days := keptDays(database); days > 0 && days < need {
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

// next is the first time after after that a digest is due.
func (d DigestConfig) next(after time.Time, zone *time.Location) time.Time {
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

// since is where the digest due at run starts counting: where the one before it
// stopped.
func (d DigestConfig) since(run time.Time) time.Time {
	if d.Schedule == "weekly" {
		return d.runAt(dateAfter(run, -7), run.Location())
	}
	return d.runAt(dateAfter(run, -1), run.Location())
}

// sleepFor waits for wait, or until ctx is cancelled.
func sleepFor(ctx context.Context, wait time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
}

// digestLoop sends each digest when it is due, until ctx is cancelled.
// shortcut: nothing records what was sent, so one due while stopped is skipped;
// keep the last run in the database if that matters.
func digestLoop(ctx context.Context, s *store, now func() time.Time, sleep func(context.Context, time.Duration)) {
	digest := config.Digest
	// A dry run sends nothing, and counts only its own database in memory.
	if digest.Schedule == "" || dryRun {
		return
	}
	run := digest.next(now(), displayZone())
	log.Info(Content("the next digest is due %s", run.Format(time.RFC1123)))
	for ctx.Err() == nil {
		// A minute at most, as a timer does not count time the machine slept.
		if wait := run.Sub(now()); wait > 0 {
			sleep(ctx, min(wait, time.Minute))
			continue
		}
		sendDigest(s, digest.since(run), run)
		run = digest.next(now(), displayZone())
	}
}

// sendDigest sends what was received from from up to to.
func sendDigest(s *store, from, to time.Time) {
	text, err := digestText(from, to)
	if err != nil {
		log.Error(Attention("unable to count messages for the digest: %v", err))
		return
	}
	message := APMessage{ACARSProcessorPrefix + "MessageText": text}
	if err := config.Digest.Send.Send(s, Delivery{Message: message, Step: digestStep, ID: strconv.FormatInt(to.Unix(), 10)}); err != nil {
		log.Warn(Attention("error sending the digest: %s", err))
	}
}

// digestText counts the saved messages that arrived from from up to to.
func digestText(from, to time.Time) (string, error) {
	total := 0
	kinds, labels, tails := map[string]int{}, map[string]int{}, map[string]int{}
	for _, table := range []struct {
		model any
		tail  string
	}{{&ACARSMessage{}, "aircraft_tail_code"}, {&VDLM2Message{}, "registration"}} {
		// SQLite compares times as text, which is out by the difference in
		// UTC offset, so ask for a day more and compare them here.
		rows, err := db.Model(table.model).Select("created_at, kind, label, "+table.tail).
			Where("created_at >= ? AND created_at < ?", from.Add(-24*time.Hour).Local(), to.Add(24*time.Hour).Local()).Rows()
		if err != nil {
			return "", err
		}
		for rows.Next() {
			var created time.Time
			var kind, label, tail sql.NullString
			if err := rows.Scan(&created, &kind, &label, &tail); err != nil {
				return "", errors.Join(err, rows.Close())
			}
			if created.Before(from) || !created.Before(to) {
				continue
			}
			total++
			kinds[cmp.Or(kind.String, "other")]++
			if label.String != "" {
				labels[label.String]++
			}
			if t := strings.TrimLeft(tail.String, "."); t != "" {
				tails[t]++
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return "", err
		}
	}
	const layout = "2006-01-02 15:04 MST"
	text := fmt.Sprintf("%s digest, %s to %s\nMessages: %d", config.Digest.Schedule, from.Format(layout), to.Format(layout), total)
	text = strings.ToUpper(text[:1]) + text[1:]
	if total > 0 {
		text += " (" + topCounts(kinds, len(kinds), "%s %d") + ")"
	}
	text += fmt.Sprintf("\nUnique tails: %d", len(tails))
	if len(labels) > 0 {
		text += "\nTop labels: " + topCounts(labels, digestTop, "%s (%d)")
	}
	if len(tails) > 0 {
		text += "\nTop tails: " + topCounts(tails, digestTop, "%s (%d)")
	}
	return text, nil
}

// topCounts lists the n names counted most, ties in the order of their names.
func topCounts(counts map[string]int, n int, format string) string {
	names := slices.SortedFunc(maps.Keys(counts), func(a, b string) int {
		return cmp.Or(cmp.Compare(counts[b], counts[a]), strings.Compare(a, b))
	})
	var parts []string
	for _, name := range names[:min(n, len(names))] {
		parts = append(parts, fmt.Sprintf(format, name, counts[name]))
	}
	return strings.Join(parts, ", ")
}
