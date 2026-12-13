package config

import (
	"strings"
	"testing"
)

func FuzzConfigValue(f *testing.F) {
	for _, s := range []string{"plain", "foo # comment", "$USER", "${HOME}", "$(command)", "a'b", "a\\b", "✨"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		// A single-quoted value must bypass both environment expansion and shell syntax.
		if !strings.ContainsAny(s, "'\r\n\x00") {
			if v, ok := value("'" + s + "'"); !ok || v != s {
				t.Fatal("literal did not round-trip")
			}
		}
		if _, ok := value("$(" + s + ")"); ok {
			t.Fatal("accepted command substitution")
		}
		if v, ok := value(s); ok && strings.ContainsRune(v, '\x00') {
			t.Fatal("accepted NUL in assignment")
		}
	})
}
