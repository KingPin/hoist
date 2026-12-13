package semver

import "testing"

func FuzzConstraints(f *testing.F) {
	f.Add("0.1.1", "0.3.0", "^0.1")
	f.Add("v1.02.3-rc.2", "1.2.3-rc.10", ">=1, <2")
	f.Add("", "dev", "~1.2")
	f.Fuzz(func(t *testing.T, a, b, rule string) {
		if Compare(a, b) != -Compare(b, a) {
			t.Fatal("asymmetric comparison")
		}
		if Valid(a) && Valid(b) && Satisfies(">="+a, b) != (Compare(b, a) >= 0) {
			t.Fatal("constraint and version comparison disagree")
		}
		if Satisfies(rule, a) && a != "" && rule != "" && !Valid(a) {
			t.Fatal("invalid version satisfied constraint")
		}
	})
}
