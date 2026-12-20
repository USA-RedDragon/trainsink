//go:build loadtest

package web_test

import (
	"testing"
	"time"
)

func TestArrival(t *testing.T) {
	t.Parallel()
	start := time.Unix(0, 0)
	if got := arrival(start, 15, 10); got.Sub(start) != 1500*time.Millisecond {
		t.Fatal(got)
	}
	if got := percentile([]time.Duration{time.Millisecond, 3 * time.Millisecond}, 99.9); got != 3 {
		t.Fatal(got)
	}
}
