package docker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

func (c Client) inspectImage(ctx context.Context, ref, platform string) (Image, error) {
	args := []string{"image", "inspect"}
	if platform != "" {
		args = append(args, "--platform", platform)
	}
	b, err := c.command(ctx, "", nil, append(args, ref)...)
	if err != nil {
		return Image{}, err
	}
	var imgs []inspection
	if json.Unmarshal(b, &imgs) != nil || len(imgs) != 1 || imgs[0].ID == "" {
		return Image{}, errors.New("invalid image inspect response")
	}
	return metadata(imgs[0].ID, imgs[0].Config.Labels), nil
}

// Isolate credentials from other workers without changing the active Docker context.
func authConfig(dir, path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("registry authfile must be absolute")
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return errors.New("registry authfile must be a readable regular file of at most 1 MiB")
	}
	var cred struct{ Username, Password, Registry string }
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, &cred) != nil || cred.Username == "" || cred.Password == "" || cred.Registry == "" {
		return errors.New("invalid registry authfile")
	}
	src := os.Getenv("DOCKER_CONFIG")
	if src == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		src = filepath.Join(home, ".docker")
	}
	src, err = filepath.Abs(src)
	if err != nil {
		return err
	}
	var config struct {
		CurrentContext string                       `json:"currentContext,omitempty"`
		Auths          map[string]map[string]string `json:"auths"`
	}
	existing, err := os.ReadFile(filepath.Join(src, "config.json"))
	if err == nil {
		if err = json.Unmarshal(existing, &config); err != nil {
			return errors.New("invalid Docker client configuration")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err = os.Symlink(filepath.Join(src, "contexts"), filepath.Join(dir, "contexts")); err != nil {
		return err
	}
	registry := cred.Registry
	switch strings.TrimSuffix(registry, "/") {
	case "docker.io", "index.docker.io":
		registry = "https://index.docker.io/v1/"
	}
	config.Auths = map[string]map[string]string{registry: {"auth": base64.StdEncoding.EncodeToString([]byte(cred.Username + ":" + cred.Password))}}
	data, err = json.Marshal(config)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "config.json"), data, 0600)
}

var sha256Digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Inspect the registry manifest Docker just pulled. The original tag can
// already point somewhere else by the time the pull process exits.
func pulledReference(image string, output []byte) (string, error) {
	var digest string
	for _, line := range strings.Split(string(output), "\n") {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), "Digest:")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if digest != "" || !sha256Digest.MatchString(value) {
			return "", errors.New("invalid or ambiguous Docker pull digest")
		}
		digest = value
	}
	if digest == "" {
		return "", errors.New("Docker pull reported no digest")
	}
	repo, pin, pinned := strings.Cut(image, "@")
	if pinned && pin != digest {
		return "", errors.New("pulled digest differs from image pin")
	}
	return digestRef(repo, digest), nil
}

func digestRef(repo, digest string) string {
	if i := strings.LastIndexByte(repo, ':'); i > strings.LastIndexByte(repo, '/') {
		repo = repo[:i]
	}
	return repo + "@" + digest
}

func registryArgs(authfile string) ([]string, func(), error) {
	if authfile == "" {
		return nil, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "hoist-auth-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	if err = authConfig(dir, authfile); err != nil {
		cleanup()
		return nil, nil, err
	}
	return []string{"--config", dir}, cleanup, nil
}

var ErrDiskSpace = errors.New("Docker free space check failed")

func (c Client) CheckSpace(ctx context.Context) error {
	if c.MinFreeSpaceMB == 0 {
		return nil
	}
	endpoint, err := c.command(ctx, "", nil, "context", "inspect", "--format", `{{(index .Endpoints "docker").Host}}`)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(strings.TrimSpace(string(endpoint)), "unix:///") {
		return errors.New("MIN_FREE_SPACE_MB requires a local Docker socket")
	}
	root, err := c.command(ctx, "", nil, "info", "--format", "{{.DockerRootDir}}")
	if err != nil {
		return err
	}
	dir := strings.TrimSpace(string(root))
	var fs syscall.Statfs_t
	if !filepath.IsAbs(dir) || syscall.Statfs(dir, &fs) != nil || fs.Bsize <= 0 {
		return errors.New("cannot measure Docker free space, check access to DockerRootDir")
	}
	free := uint64(fs.Bavail) * uint64(fs.Bsize) / 1_000_000
	if free < uint64(c.MinFreeSpaceMB) {
		return fmt.Errorf("Docker free space %d MB below minimum %d MB, free space before retrying", free, c.MinFreeSpaceMB)
	}
	return nil
}

func (c Client) Pull(ctx context.Context, s Service, authfile string) (Image, error) {
	if !s.prepared {
		return Image{}, errors.New("pull requires preflight")
	}
	if err := c.CheckSpace(ctx); err != nil {
		return Image{}, fmt.Errorf("%w: %w", ErrDiskSpace, err)
	}
	args, cleanup, err := registryArgs(authfile)
	if err != nil {
		return Image{}, err
	}
	defer cleanup()
	args = append(args, "pull")
	if s.Platform != "" {
		args = append(args, "--platform", s.Platform)
	}
	output, err := c.command(ctx, "", nil, append(args, s.Image)...)
	if err != nil {
		return Image{}, err
	}
	ref, err := pulledReference(s.Image, output)
	if err != nil {
		return Image{}, err
	}
	return c.inspectImage(ctx, ref, s.Platform)
}
