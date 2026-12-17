package selfupdate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestUpdateNotes(t *testing.T) {
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	history := `[{"tag_name":"v2.0.0"},{"tag_name":"v1.9.0"},{"tag_name":"v2.11.0"},
 {"tag_name":"v2.9.2","draft":true},{"tag_name":"v2.9.1","prerelease":true},
 {"tag_name":"v2.10.0-rc.1"},{"tag_name":"v2.10.0"}`
	for i := 1; i <= 9; i++ {
		history += fmt.Sprintf(`,{"tag_name":"v2.%d.0","name":"Release %d","body":"Notes %d"}`, i, i, i)
	}
	history += "]"
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/repos/KingPin/hoist/releases" {
			t.Fatal(r.URL)
		}
		body := history
		switch r.URL.Query().Get("page") {
		case "1":
			body = "[" + strings.Repeat("{},", 29) + `{"tag_name":"v2.10.0"}]`
		case "2":
		default:
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	latest := release{Tag: "v2.10.0", Name: "v2.10.0 — Service holds", Body: "New\r\n\x1b[2Jstuff"}
	var out strings.Builder
	printNotes(context.Background(), &out, "2.0.0", latest)
	want := "v2.10.0 — Service holds\nNew\n[2Jstuff\n\nv2.9.0 — Release 9\nNotes 9\n\nv2.8.0 — Release 8\nNotes 8\n\n"
	for i := 7; i >= 1; i-- {
		want += fmt.Sprintf("v2.%d.0 — Release %d\n", i, i)
	}
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
	history = "invalid"
	out.Reset()
	printNotes(context.Background(), &out, "2.0.0", release{Tag: "v2.1.0", Body: "Latest notes"})
	if !strings.HasPrefix(out.String(), "v2.1.0\nLatest notes\n") || !strings.Contains(out.String(), "https://github.com/KingPin/hoist/releases") {
		t.Fatal(out.String())
	}
}
