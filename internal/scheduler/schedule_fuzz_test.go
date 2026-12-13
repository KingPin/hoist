package scheduler

import (
	"context"
	"strings"
	"testing"
)

func FuzzCron(f *testing.F) {
	for _, s := range []string{"hourly", "@reboot", "0,30 0-6 * JAN-DEC MON-FRI", "59 23 1 1 6", "0 * * * *\ninvalid"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, expr string) {
		ctx := context.Background()
		parsed, err := schedule(ctx, "cron", expr)
		if err != nil {
			return
		}
		if strings.ContainsAny(parsed, "\x00\r\n") {
			t.Fatal("unsafe scheduler output")
		}
		again, err := schedule(ctx, "cron", parsed)
		if err != nil || again != parsed {
			t.Fatal("unstable schedule normalization")
		}
	})
}
