package model

import (
	"testing"
	"time"
)

func TestPeriod(t *testing.T) {
	for s, n := range map[string]time.Duration{"PT6H": 6 * time.Hour, "P7D": 168 * time.Hour, "PT10M": 10 * time.Minute, "P1M": 0, "PT0S": 0, "PT1.2H": 0, "PT9999999H": 0, "-1": 0, "PT10S": 10 * time.Second} {
		if got := Period(s); got != n {
			t.Fatalf("%s: %v", s, got)
		}
	}
}
func TestNames(t *testing.T) {
	for _, s := range []string{"", "--", "../root", "test/../", "UPPER", "bad\nname", "a*b", "x y", "a|b"} {
		if Name(s) {
			t.Fatalf("accepted %q", s)
		}
	}
}
