package docker

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

func (c Client) Local(ctx context.Context, id string) (Image, error) {
	if !sha256Digest.MatchString(id) {
		return Image{}, errors.New("expected a full local image ID")
	}
	img, err := c.inspectImage(ctx, id, "")
	if err != nil {
		return Image{}, err
	}
	if img.ID != id {
		return Image{}, errors.New("local image ID changed")
	}
	return img, nil
}

var retainedTag = regexp.MustCompile(`^hoist-retained:[0-9a-f]{12,64}$`)

// Docker has no compare-and-swap tag API. Reserve this namespace for the
// run-lock owner and reject conflicts before touching a tag.
func (c Client) retained(ctx context.Context, img Image, ref string) (bool, error) {
	if !retainedTag.MatchString(ref) || !sha256Digest.MatchString(img.ID) {
		return false, errors.New("invalid retention tag or image ID")
	}
	out, err := c.command(ctx, "", nil, "image", "ls", "--no-trunc", "--format", "{{.ID}}", "--filter", "reference="+ref)
	if err != nil {
		return false, err
	}
	id := strings.TrimSpace(string(out))
	if id != "" && id != img.ID {
		return false, errors.New("retention tag points at a different image")
	}
	return id != "", nil
}

func (c Client) Keep(ctx context.Context, img Image, ref string) error {
	if found, err := c.retained(ctx, img, ref); err != nil || found {
		return err
	}
	if _, err := c.command(ctx, "", nil, "image", "tag", img.ID, ref); err != nil {
		return err
	}
	found, err := c.retained(ctx, img, ref)
	if err == nil && !found {
		return errors.New("retained image missing after tag")
	}
	return err
}

func (c Client) Forget(ctx context.Context, img Image, ref string) error {
	if found, err := c.retained(ctx, img, ref); err != nil || !found {
		return err
	}
	_, err := c.command(ctx, "", nil, "image", "rm", "--no-prune", ref)
	return err
}
