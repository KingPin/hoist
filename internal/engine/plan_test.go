package engine

import (
	"errors"
	"github.com/KingPin/hoist/internal/config"
	"github.com/KingPin/hoist/internal/docker"
	"testing"
	"time"
)

func TestPlan(t *testing.T) {
	s := docker.Service{Name: "web", Project: "proj", Replicas: []docker.Container{{Name: "a"}, {Name: "b"}}, Labels: map[string]string{"org.hotio.pullio.nightly.update": "1", "com.sumguy.hoist.nightly.update": "off", "org.hotio.pullio.nightly.notify": "yes", "com.sumguy.hoist.nightly.pause_until": "2099-01-01"}}
	opts := config.Options{"TAG": "nightly"}
	plan := func() PlanEntry { return Plan([]docker.Service{s}, opts, time.Now())[0] }
	p := plan()
	if p.Update || !p.Notify || p.Status != "paused" {
		t.Fatal(p)
	}
	delete(s.Labels, "com.sumguy.hoist.nightly.pause_until")
	opts["EXCLUDE"] = "a"
	if plan().Status != "update_failed" {
		t.Fatal("partial selection")
	}
	opts["EXCLUDE"] = ""
	if plan().Status != "" {
		t.Fatal("eligible")
	}
	for _, c := range []struct {
		w, now string
		ok     bool
	}{{"22:00-04:00", "00:01", true}, {"22:00-04:00", "04:00", false}, {"01:00-02:00", "01:00", true}} {
		if InWindow(c.w, c.now) != c.ok {
			t.Error(c)
		}
	}
}

func TestPreviewReportsIncompleteSelection(t *testing.T) {
	p := PlanEntry{Selected: []string{"one"}}
	p.fail(errors.New("partial replica selection"))
	if err := Preview([]PlanEntry{p}, config.Options{"LIST": "true", "CACHE_LOCATION": t.TempDir()}); err == nil {
		t.Fatal("ambiguous service omitted from errors")
	}
}
