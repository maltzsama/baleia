package schedule

import (
	"strings"
	"testing"
	"time"
)

// TestParseCron_IsStandardFiveField pins #139: the expression is
// "minute hour day-of-month month day-of-week", not "second minute hour ...".
func TestParse_IsStandardFiveField(t *testing.T) {
	t.Parallel()
	s, _, err := Parse("0 3 * * *")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	from := time.Date(2026, 10, 13, 19, 10, 0, 0, time.UTC)
	if got, want := s.Next(from), time.Date(2026, 10, 14, 3, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("next run of '0 3 * * *' after %s = %s, want %s (daily at 03:00, not hourly at :03)", from, got, want)
	}
	s, _, err = Parse("*/15 9-17 * * 1-5")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// Friday 17:50 -> next is Monday 09:00.
	fri := time.Date(2026, 10, 16, 17, 50, 0, 0, time.UTC)
	if got, want := s.Next(fri), time.Date(2026, 10, 19, 9, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("weekday window next = %s, want %s", got, want)
	}
}

func TestParse_Rejects(t *testing.T) {
	t.Parallel()
	for name, expr := range map[string]string{
		"every minute":      "* * * * *",
		"every 4 minutes":   "*/4 * * * *",
		"six fields":        "0 0 3 * * *",
		"garbage":           "nope",
		"empty":             "",
		"out of range hour": "0 25 * * *",
	} {
		if _, _, err := Parse(expr); err == nil {
			t.Errorf("%s: %q was accepted", name, expr)
		}
	}
	for _, ok := range []string{"*/5 * * * *", "0 */6 * * *", "30 2 * * 0"} {
		if _, _, err := Parse(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
}

func TestLocation(t *testing.T) {
	t.Parallel()
	loc, expr := Location("CRON_TZ=America/Sao_Paulo 0 3 * * *")
	if loc.String() != "America/Sao_Paulo" || expr != "0 3 * * *" {
		t.Errorf("CronLocation = %s, %q", loc, expr)
	}
	if loc, expr := Location("0 3 * * *"); loc != time.UTC || expr != "0 3 * * *" {
		t.Errorf("no prefix = %s, %q; want UTC", loc, expr)
	}
}

func TestNext5(t *testing.T) {
	t.Parallel()
	if p := Next5("*/5 * * * *"); !p.Valid || len(p.Next) != 5 || !p.MinIntervalOK {
		t.Errorf("every 5 minutes = %+v", p)
	}
	if p := Next5("* * * * *"); !p.Valid || p.MinIntervalOK {
		t.Errorf("every minute = %+v; valid but below the minimum interval", p)
	}
	if p := Next5("nope"); p.Valid || p.Error == "" || p.Next == nil {
		t.Errorf("garbage = %+v", p)
	}
}

func TestNext5_NamesTheZoneTheFieldsAreReadIn(t *testing.T) {
	t.Parallel()
	if p := Next5("0 3 * * *"); p.TimeZone != "UTC" {
		t.Errorf("no prefix: zone = %q, want UTC", p.TimeZone)
	}
	p := Next5("CRON_TZ=America/Sao_Paulo 0 3 * * *")
	if !p.Valid || p.TimeZone != "America/Sao_Paulo" {
		t.Fatalf("prefixed = %+v", p)
	}
	// 03:00 in São Paulo (UTC-3, no daylight saving) is 06:00 UTC.
	if got := p.Next[0].UTC().Hour(); got != 6 {
		t.Errorf("first run at %s, want 06:00 UTC", p.Next[0])
	}
}

func TestZone_UnknownIsRefusedNotRunAsUTC(t *testing.T) {
	t.Parallel()
	for name, expr := range map[string]string{
		"unknown zone":   "CRON_TZ=Mars/Olympus 0 3 * * *",
		"no fields":      "CRON_TZ=America/Sao_Paulo",
		"lower case tag": "cron_tz=Nowhere/Land 0 3 * * *",
	} {
		if p := Next5(expr); p.Valid || p.Error == "" {
			t.Errorf("%s: preview = %+v", name, p)
		}
		if _, _, err := Parse(expr); err == nil {
			t.Errorf("%s: Parse accepted %q", name, expr)
		}
	}
	if p := Next5("CRON_TZ=Mars/Olympus 0 3 * * *"); !strings.Contains(p.Error, "unknown time zone") {
		t.Errorf("error = %q", p.Error)
	}
}

// The preview and the scheduler share one calculation, so they agree on the
// nights daylight saving changes. A daily 02:30 in New York does not exist on
// 2026-03-08, and the scheduler skips that day; the preview shows the skip
// instead of promising a run.
func TestNext5From_DaylightSaving(t *testing.T) {
	t.Parallel()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tz database")
	}
	expr := "CRON_TZ=America/New_York 30 2 * * *"
	sched, _, err := Parse(expr)
	if err != nil {
		t.Fatal(err)
	}
	for _, from := range []time.Time{
		time.Date(2026, 3, 6, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC),
	} {
		p := Next5From(expr, from)
		ref := from.In(ny)
		for i, got := range p.Next {
			ref = sched.Next(ref)
			if !got.Equal(ref) {
				t.Errorf("from %s run %d: preview %s, scheduler %s", from.Format("2006-01-02"), i, got, ref)
			}
		}
	}
}

func TestNext5From_ASkippedLocalTimeIsNotPromised(t *testing.T) {
	t.Parallel()
	p := Next5From("CRON_TZ=America/New_York 30 2 * * *", time.Date(2026, 3, 6, 12, 0, 0, 0, time.UTC))
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tz database")
	}
	for _, run := range p.Next {
		if y, m, d := run.In(ny).Date(); y == 2026 && m == time.March && d == 8 {
			t.Errorf("a run is promised on %s, a local time that does not exist", run.In(ny))
		}
	}
}
