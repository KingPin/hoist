package engine

import (
	"strings"
	"testing"
)

func FuzzLabelPrecedence(f *testing.F) {
	f.Add("", "yes", "false")
	f.Add(".nightly", "no", "")
	f.Add("blue", "on", "true")
	f.Fuzz(func(t *testing.T, tag, legacy, current string) {
		prefix := tag
		if tag != "" && !strings.HasPrefix(tag, ".") {
			prefix = "." + tag
		}
		raw := map[string]string{"org.hotio.pullio" + prefix + ".update": legacy, "com.sumguy.hoist" + prefix + ".update": current}
		if v, ok := labels(raw, tag)["update"]; !ok || v != current {
			t.Fatal("lost primary update label")
		}
		delete(raw, "com.sumguy.hoist"+prefix+".update")
		if v, ok := labels(raw, tag)["update"]; !ok || v != legacy {
			t.Fatal("lost legacy fallback")
		}
	})
}
