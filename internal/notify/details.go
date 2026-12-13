package notify

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

var ghcrImage = regexp.MustCompile(`^ghcr\.io/([a-z0-9_-]+/[a-z0-9_.-]+)(?:[:@].*)?$`)

// Use the matching repository's release index. OCI version labels need not be Git tags.
func releaseLink(e Event) string {
	m := ghcrImage.FindStringSubmatch(e.Image)
	if m == nil || strings.Contains(m[1], "/.") {
		return ""
	}
	base := "https://github.com/" + m[1]
	source := strings.TrimSuffix(strings.TrimSuffix(e.Source, "/"), ".git")
	if strings.EqualFold(source, base) || strings.EqualFold(e.ReleaseURL, base+"/releases") {
		return base + "/releases"
	}
	return ""
}

func (e Event) details() string {
	var lines []string
	if e.Project != "" {
		lines = append(lines, "Project: "+e.Project+"/"+e.Service)
	}
	if e.OldVersion != "" && e.NewVersion != "" {
		lines = append(lines, fmt.Sprintf("Version: %s → %s", e.OldVersion, e.NewVersion))
	}
	if e.Replicas > 0 {
		lines = append(lines, fmt.Sprintf("Replicas: %d", e.Replicas))
	}
	if e.Health != "" {
		lines = append(lines, "Health: "+e.Health)
	}
	if e.Duration > 0 {
		lines = append(lines, "Duration: "+e.Duration.Round(time.Millisecond).String())
	}
	if e.Recovery != "" {
		lines = append(lines, "Recovery: "+strings.ReplaceAll(e.Recovery, "_", " "))
	} else if e.RollbackAvailable {
		lines = append(lines, "Rollback available")
	}
	if e.ReleaseURL != "" {
		lines = append(lines, e.ReleaseURL)
	}
	return strings.Join(lines, "\n")
}
