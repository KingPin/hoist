package selfupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/KingPin/hoist/v2/internal/semver"
)

const releasesURL = "https://api.github.com/repos/" + repo + "/releases"

type release struct {
	Tag               string `json:"tag_name"`
	Name, Body        string
	Draft, Prerelease bool
}

func printNotes(ctx context.Context, w io.Writer, current string, latest release) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	releases := []release{latest}
	incomplete := false
	for page := 1; ; page++ {
		url := fmt.Sprintf("%s?per_page=30&page=%d", releasesURL, page)
		raw, err := download(ctx, url, 5*time.Second, 4<<20)
		var batch []release
		if err != nil || json.Unmarshal(raw, &batch) != nil || batch == nil {
			incomplete = true
			break
		}
		for _, r := range batch {
			if r.Draft || r.Prerelease || !strings.HasPrefix(r.Tag, "v") || !semver.Valid(r.Tag) || strings.Contains(r.Tag, "-") {
				continue
			}
			if semver.Compare(r.Tag, current) > 0 && semver.Compare(r.Tag, latest.Tag) < 0 {
				releases = append(releases, r)
			}
		}
		if len(batch) < 30 {
			break
		}
	}
	slices.SortFunc(releases, func(a, b release) int { return semver.Compare(b.Tag, a.Tag) })
	for i, r := range releases {
		title := strings.Join(strings.Fields(terminalText(r.Name)), " ")
		if title == "" {
			title = r.Tag
		} else if !strings.Contains(title, r.Tag) {
			title = r.Tag + " — " + title
		}
		fmt.Fprintln(w, title)
		if i < 3 {
			if body := terminalText(r.Body); body != "" {
				fmt.Fprintln(w, body)
			}
			fmt.Fprintln(w)
		}
	}
	if incomplete {
		fmt.Fprintf(w, "Release history incomplete. See https://github.com/%s/releases\n", repo)
	}
}

func terminalText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s))
}
