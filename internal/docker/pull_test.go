package docker

import (
	"strings"
	"testing"
)

func TestRejectDeviceCredentials(t *testing.T) {
	if err := authConfig(t.TempDir(), "/dev/null"); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("expected refusal before reading device: %v", err)
	}
}
