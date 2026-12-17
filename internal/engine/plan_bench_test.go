package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
)

func BenchmarkFleetPlan(b *testing.B) {
	for _, n := range []int{10, 100, 1000} {
		b.Run(fmt.Sprintf("%d", n), func(b *testing.B) {
			now := time.Unix(0, 0)
			fleet := make([]docker.Service, n)
			for i := range fleet {
				name := fmt.Sprintf("service-%d", i)
				fleet[i] = docker.Service{Name: name, Project: "bench", WorkDir: "/srv/bench", Image: "example:latest", Replicas: []docker.Container{{Name: name}}, Labels: map[string]string{"com.sumguy.hoist.update": "true", "com.sumguy.hoist.group": "bench"}}
			}
			opts := config.Options{}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if got := len(Plan(fleet, opts, now)); got != n {
					b.Fatalf("planned %d of %d services", got, n)
				}
			}
		})
	}
}
