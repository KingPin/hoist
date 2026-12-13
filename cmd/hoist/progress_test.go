package main

import (
	"testing"
	"time"
)

func TestLongElapsed(t *testing.T) {
	for d, want := range map[time.Duration]string{
		59 * time.Second:          "59.00s",
		time.Minute:               "1m 0s",
		175 * time.Second:         "2m 55s",
		119900 * time.Millisecond: "2m 0s",
	} {
		if got := elapsed(d); got != want {
			t.Errorf("%s: got %s, want %s", d, got, want)
		}
	}
}
