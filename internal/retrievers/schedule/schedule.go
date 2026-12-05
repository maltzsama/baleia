// Package schedule parses retriever cron expressions: five standard fields,
// an optional CRON_TZ=<IANA> prefix, and a minimum interval between runs
// (#118, #139). It has no dependencies, so the API and the worker share it.
package schedule

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron"
)

// MinInterval is the shortest time allowed between two refreshes.
const MinInterval = 5 * time.Minute

// Parse parses a standard five-field cron expression (minute hour
// day-of-month month day-of-week), optionally prefixed with CRON_TZ=<IANA>,
// and enforces MinInterval.
func Parse(expr string) (cron.Schedule, *time.Location, error) {
	loc, clean, err := zone(expr)
	if err != nil {
		return nil, loc, err
	}
	schedule, err := cron.ParseStandard(clean)
	if err != nil {
		return nil, loc, errors.New("invalid cron expression: " + err.Error())
	}
	// Sampled across three consecutive runs.
	ref := time.Now().In(loc)
	t1 := schedule.Next(ref)
	t2 := schedule.Next(t1)
	t3 := schedule.Next(t2)
	if t2.Sub(t1) < MinInterval || t3.Sub(t2) < MinInterval {
		return nil, loc, errors.New("cron minimum interval is 5 minutes")
	}
	return schedule, loc, nil
}

const tzPrefix = "CRON_TZ="

// zone reads the optional CRON_TZ=<IANA> prefix. A prefix that names no known
// zone is an error, not UTC: the schedule would otherwise run at hours the
// person did not ask for (#1269).
func zone(expr string) (*time.Location, string, error) {
	expr = strings.TrimSpace(expr)
	if !strings.HasPrefix(strings.ToUpper(expr), tzPrefix) {
		return time.UTC, expr, nil
	}
	rest := strings.TrimSpace(expr[len(tzPrefix):])
	name, fields, found := strings.Cut(rest, " ")
	if !found {
		return time.UTC, expr, errors.New("invalid cron expression: CRON_TZ needs a time zone and five fields")
	}
	loc, err := time.LoadLocation(strings.TrimSpace(name))
	if err != nil {
		return time.UTC, expr, fmt.Errorf("unknown time zone %q: use an IANA name such as America/Sao_Paulo", name)
	}
	return loc, strings.TrimSpace(fields), nil
}

// Location reads the optional CRON_TZ=<IANA> prefix and returns the
// expression the parser understands; UTC without a valid prefix. A stored
// expression was accepted by Parse, so its prefix is valid.
func Location(expr string) (*time.Location, string) {
	loc, clean, err := zone(expr)
	if err != nil {
		return time.UTC, strings.TrimSpace(expr)
	}
	return loc, clean
}

// Preview is the next runs of an expression, for the editor (#118); the
// browser never evaluates cron itself.
type Preview struct {
	Valid bool
	// Error is why an invalid expression was rejected.
	Error string
	Next  []time.Time
	// MinIntervalOK is false when two runs are closer than MinInterval.
	MinIntervalOK bool
	// TimeZone is the IANA name of the zone the fields are read in: the
	// CRON_TZ prefix, UTC without one (#1269).
	TimeZone string
}

// Next5 returns the next five runs of expr, in UTC.
func Next5(expr string) Preview { return Next5From(expr, time.Now()) }

// Next5From is Next5 counted from a given instant, the same arithmetic the
// scheduler does with the clock (tests pin it, daylight saving included).
func Next5From(expr string, from time.Time) Preview {
	loc, clean, err := zone(expr)
	if err != nil {
		return Preview{Error: err.Error(), Next: []time.Time{}, TimeZone: loc.String()}
	}
	schedule, err := cron.ParseStandard(clean)
	if err != nil {
		return Preview{Error: "invalid cron expression: " + err.Error(), Next: []time.Time{}, TimeZone: loc.String()}
	}
	next := make([]time.Time, 0, 5)
	ref := from.In(loc)
	for range 5 {
		ref = schedule.Next(ref)
		next = append(next, ref.UTC())
	}
	ok := true
	for i := 1; i < len(next); i++ {
		if next[i].Sub(next[i-1]) < MinInterval {
			ok = false
			break
		}
	}
	return Preview{Valid: true, Next: next, MinIntervalOK: ok, TimeZone: loc.String()}
}
