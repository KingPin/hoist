// Package selfupdate installs versioned, checksummed Hoist release binaries.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/notify"
	"github.com/KingPin/hoist/v2/internal/semver"
)

const repo = "KingPin/hoist"
const maxBinary = 128 << 20

type cache struct {
	Checked           time.Time
	Version, Notified string
	Delivered         map[string]string `json:",omitempty"`
}

func Check(ctx context.Context, cfg config.Options, version string, explicit, force, refresh bool) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return err
	}
	return check(ctx, cfg, version, explicit, force, refresh, bin)
}

func check(ctx context.Context, cfg config.Options, version string, explicit, force, refresh bool, bin string) error {
	if !explicit && !cfg.ChecksReleases(os.Geteuid()) {
		return nil
	}
	dir := cfg["CACHE_LOCATION"]
	path := filepath.Join(dir, "release-v2.json")
	var c cache
	if raw, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(raw, &c) != nil {
			c = cache{}
		}
	}
	ttl := 6 * time.Hour
	if seconds, err := strconv.Atoi(cfg["UPDATE_CHECK_CACHE_TTL"]); err == nil {
		ttl = time.Duration(seconds) * time.Second
	}
	var latest release
	age := time.Since(c.Checked)
	if explicit || refresh || age < 0 || age >= ttl || !semver.Valid(c.Version) {
		timeout := 5 * time.Second
		if explicit {
			timeout = 15 * time.Second
		}
		raw, err := download(ctx, releasesURL+"/latest", timeout, 2<<20)
		if err != nil {
			return err
		}
		if json.Unmarshal(raw, &latest) != nil || !strings.HasPrefix(latest.Tag, "v") || !semver.Valid(latest.Tag) {
			return errors.New("invalid release tag")
		}
		c.Version = strings.TrimPrefix(latest.Tag, "v")
		c.Checked = time.Now()
	}
	current := strings.TrimPrefix(version, "v")
	newer := semver.Compare(c.Version, current) > 0
	link := "https://github.com/" + repo + "/releases/tag/v" + c.Version
	var alert error
	if newer && !explicit && c.Notified != c.Version {
		log.Printf("Hoist v%s available. Run hoist --update to upgrade.\n", c.Version)
		if c.Delivered == nil {
			c.Delivered = make(map[string]string)
		}
		alert = notify.Release(ctx, cfg, current, c.Version, link, c.Delivered)
		if alert == nil {
			c.Notified = c.Version
			c.Delivered = nil
		}
	}
	if err := save(path, c); err != nil {
		return err
	}
	if !newer && !(explicit && force && c.Version == current) {
		if explicit {
			fmt.Println("Already up to date")
		}
		return alert
	}
	if !explicit && cfg["UPDATE_CHECK"] != "update" {
		return alert
	}
	if explicit && newer {
		printNotes(ctx, os.Stdout, current, latest)
	}
	if explicit && !force {
		fmt.Printf("Install Hoist v%s? [y/N] ", c.Version)
		var answer string
		if _, err := fmt.Scanln(&answer); err != nil || !strings.EqualFold(answer, "y") {
			return nil
		}
	}
	if err := install(ctx, bin, c.Version); err != nil {
		return errors.Join(alert, err)
	}
	log.Printf("Installed Hoist v%s\n", c.Version)
	return alert
}

func save(path string, c cache) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".release-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(c)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func download(ctx context.Context, url string, timeout time.Duration, limit int64) ([]byte, error) {
	client := http.Client{Timeout: timeout, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) >= 10 {
			return errors.New("invalid redirect")
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Hoist")
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("release download failed")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("release download: HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, errors.New("invalid release download")
	}
	return b, nil
}

func install(ctx context.Context, bin, version string) error {
	asset := "hoist-" + runtime.GOOS + "-" + runtime.GOARCH
	base := "https://github.com/" + repo + "/releases/download/v" + version + "/" + asset
	sum, err := download(ctx, base+".sha256", 15*time.Second, 4096)
	if err != nil {
		return err
	}
	expected := strings.Fields(string(sum))
	if len(expected) == 0 || len(expected[0]) != 64 {
		return errors.New("invalid release checksum")
	}
	data, err := download(ctx, base, 2*time.Minute, maxBinary)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != expected[0] {
		return errors.New("release checksum mismatch")
	}
	info, err := os.Stat(bin)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(bin), ".hoist-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	build, err := buildinfo.ReadFile(f.Name())
	if err != nil || (build.Path != "github.com/"+repo+"/cmd/hoist" && build.Path != "github.com/"+repo+"/v2/cmd/hoist") {
		return errors.New("invalid release target")
	}
	settings := map[string]string{}
	for _, s := range build.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != runtime.GOOS || settings["GOARCH"] != runtime.GOARCH {
		return errors.New("wrong release target")
	}
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probe, f.Name(), "--version").Output()
	if err != nil || strings.TrimSpace(string(out)) != "hoist v"+version {
		return errors.New("release version does not match tag")
	}
	return os.Rename(f.Name(), bin)
}
