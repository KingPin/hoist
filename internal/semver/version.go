// Package semver implements Hoist's constraint syntax, including same-major ^0.x.
package semver

import (
	"golang.org/x/mod/semver"
	"strings"
)

func normalize(v string) string {
	v = strings.TrimPrefix(v, "v")
	core := v
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		core = v[:i]
	}
	parts := strings.Split(core, ".")
	for i, s := range parts {
		if s != "" {
			parts[i] = strings.TrimLeft(s, "0")
			if parts[i] == "" {
				parts[i] = "0"
			}
		}
	}
	return "v" + strings.Join(parts, ".") + v[len(core):]
}

func Compare(a, b string) int { return semver.Compare(normalize(a), normalize(b)) }
func Valid(v string) bool     { return semver.IsValid(normalize(v)) }
func Satisfies(rule, v string) bool {
	if rule == "" || v == "" {
		return true
	}
	v = normalize(v)
	if !semver.IsValid(v) {
		return false
	}
	for _, part := range strings.Split(rule, ",") {
		part = strings.TrimSpace(part)
		ref := strings.TrimLeft(part, "^~<>=")
		op := part[:len(part)-len(ref)]
		ref = normalize(strings.TrimSpace(ref))
		if !semver.IsValid(ref) {
			return false
		}
		n := semver.Compare(v, ref)
		var ok bool
		switch op {
		case "^":
			ok = n >= 0 && semver.Major(v) == semver.Major(ref)
		case "~":
			ok = n >= 0 && semver.MajorMinor(v) == semver.MajorMinor(ref)
		case "<":
			ok = n < 0
		case ">":
			ok = n > 0
		case "<=":
			ok = n <= 0
		case ">=":
			ok = n >= 0
		case "", "=":
			ok = n == 0
		}
		if !ok {
			return false
		}
	}
	return true
}
