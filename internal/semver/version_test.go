package semver

import "testing"

func TestConstraints(t *testing.T) {
	for _, c := range []struct {
		rule, v string
		want    bool
	}{
		{"^0.1.2", "v0.5.1", true}, {"~1.2", "1.3", false}, {">=1, <2", "1.08.0", true}, {"<1.0.0-rc.10", "1.0.0-rc.2", true}, {">1.0", "", true}, {"1.2.3", "bogus", false}, {"<1.2", "1.2", false}, {"=1", "1.0.0+build", true},
	} {
		if Satisfies(c.rule, c.v) != c.want {
			t.Error(c)
		}
	}
}
