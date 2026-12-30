package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestRefusesSnapshotIsolation(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "no error"},
		{name: "unknown variable", err: fmt.Errorf("ping mysql store: %w",
			errors.New("Error 1193 (HY000): Unknown system variable 'innodb_snapshot_isolation'")), want: true},
		{name: "another unknown variable", err: errors.New("Error 1193 (HY000): Unknown system variable 'no_such'")},
		{name: "access denied", err: errors.New("Error 1045 (28000): Access denied for user 'u'@'h'")},
		{name: "unreachable", err: errors.New("dial tcp 127.0.0.1:1: connect: connection refused")},
		{name: "deadline", err: context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := refusesSnapshotIsolation(tt.err); got != tt.want {
				t.Errorf("refusesSnapshotIsolation(%v) = %t, want %t", tt.err, got, tt.want)
			}
		})
	}
}

func TestDSNSets(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		dsn  string
		want bool
	}{
		{name: "no parameters", dsn: "u:p@tcp(h:3306)/db"},
		{name: "other parameters", dsn: "u:p@tcp(h:3306)/db?parseTime=true&timeout=1s"},
		{name: "set", dsn: "u:p@tcp(h:3306)/db?parseTime=true&innodb_snapshot_isolation=ON", want: true},
		{name: "upper case", dsn: "u:p@tcp(h:3306)/?INNODB_SNAPSHOT_ISOLATION=0", want: true},
		{name: "session scope", dsn: "u:p@tcp(h:3306)/db?@@session.innodb_snapshot_isolation=1", want: true},
		{name: "question mark in the password", dsn: "u:a?innodb_snapshot_isolation=1@tcp(h:3306)/db"},
		{name: "name without a value", dsn: "u:p@tcp(h:3306)/db?innodb_snapshot_isolation"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := dsnSets(tt.dsn, snapshotIsolationVariable); got != tt.want {
				t.Errorf("dsnSets(%q) = %t, want %t", tt.dsn, got, tt.want)
			}
		})
	}
}
