package app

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

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	log "github.com/sirupsen/logrus"
)

// Most labels and tails a digest lists.
const digestTop = 5

// sleepFor waits for wait, or until ctx is cancelled.
func sleepFor(ctx context.Context, wait time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
}

// DigestLoop sends each digest when it is due, until ctx is cancelled. digest is
// its run's, as config.Active is the next run's once that one starts.
// shortcut: nothing records what was sent, so one due while stopped is skipped;
// keep the last run in the database if that matters.
func DigestLoop(ctx context.Context, digest config.DigestConfig, s *core.Store, now func() time.Time, sleep func(context.Context, time.Duration)) {
	// A dry run sends nothing, and counts only its own database in memory.
	if digest.Schedule == "" || core.DryRun {
		return
	}
	run := digest.Next(now(), core.DisplayZone())
	log.Info(core.Content("the next digest is due %s", run.Format(time.RFC1123)))
	for ctx.Err() == nil {
		// A minute at most, as a timer does not count time the machine slept.
		if wait := run.Sub(now()); wait > 0 {
			sleep(ctx, min(wait, time.Minute))
			continue
		}
		sendDigest(s, digest, digest.Since(run), run)
		run = digest.Next(now(), core.DisplayZone())
	}
}

// sendDigest sends what was received from from up to to.
func sendDigest(s *core.Store, digest config.DigestConfig, from, to time.Time) {
	text, err := digestText(digest.Schedule, from, to)
	if err != nil {
		log.Error(core.Attention("unable to count messages for the digest: %v", err))
		return
	}
	message := core.APMessage{core.ACARSProcessorPrefix + "MessageText": text}
	if err := digest.Send.Send(s, core.Delivery{Message: message, Step: receivers.DigestStep, ID: strconv.FormatInt(to.Unix(), 10)}); err != nil {
		log.Warn(core.Attention("error sending the digest: %s", err))
	}
}

// digestText counts the saved messages that arrived from from up to to.
func digestText(schedule string, from, to time.Time) (string, error) {
	total := 0
	kinds, labels, tails := map[string]int{}, map[string]int{}, map[string]int{}
	for _, table := range []struct {
		model any
		tail  string
	}{{&core.ACARSMessage{}, "aircraft_tail_code"}, {&core.VDLM2Message{}, "registration"}} {
		// SQLite compares times as text, which is out by the difference in
		// UTC offset, so ask for a day more and compare them here. Naming both
		// values of processed lets the index on it and created_at serve the days:
		// the whole table was read without it, and nothing is saved meanwhile.
		rows, err := core.DB.Model(table.model).Select("created_at, kind, label, "+table.tail).
			Where("processed IN (0, 1) AND created_at >= ? AND created_at < ?", from.Add(-24*time.Hour).Local(), to.Add(24*time.Hour).Local()).Rows()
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
	text := fmt.Sprintf("%s digest, %s to %s\nMessages: %d", schedule, from.Format(layout), to.Format(layout), total)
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
