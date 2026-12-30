package config

import (
	"testing"
	"time"
)

//nolint:paralleltest // t.Setenv
func TestResultRetention(t *testing.T) {
	c := loadWith(t, nil)
	if err := validate(c); err != nil {
		t.Fatal(err)
	}
	if got := c.ResultRetentionWindow(); got != 7*24*time.Hour {
		t.Errorf("default = %s, want 7d", got)
	}
	if (&Config{}).ResultRetentionWindow() != DefaultResultRetention {
		t.Error("a Config never loaded must not delete results at once")
	}
	for value, want := range map[string]time.Duration{"30d": 30 * 24 * time.Hour, "36h": 36 * time.Hour, "1d": 24 * time.Hour} {
		c := loadWith(t, map[string]string{"BALEIA_RESULT_RETENTION": value})
		if err := validate(c); err != nil || c.ResultRetentionWindow() != want {
			t.Errorf("%q = %s, %v", value, c.ResultRetentionWindow(), err)
		}
	}
}

//nolint:paralleltest // t.Setenv
func TestResultRetentionRefuses(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"unreadable":      {"BALEIA_RESULT_RETENTION": "a week"},
		"zero":            {"BALEIA_RESULT_RETENTION": "0"},
		"negative":        {"BALEIA_RESULT_RETENTION": "-7d"},
		"under a day":     {"BALEIA_RESULT_RETENTION": "23h"},
		"overflow":        {"BALEIA_RESULT_RETENTION": "9999999999d"},
		"running script":  {"BALEIA_RESULT_RETENTION": "1d", "BALEIA_EXECUTION_TIMEOUT": "24h"},
		"long executions": {"BALEIA_EXECUTION_TIMEOUT": "168h"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validate(loadWith(t, env)); err == nil {
				t.Errorf("%v was accepted", env)
			}
		})
	}
}
