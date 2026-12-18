package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"
)

const captureImageDigestsTimeout = 5 * time.Second

var composeImagesCmd = func(ctx context.Context, project string) ([]byte, error) {
	cmd := exec.CommandContext(ctx,
		"docker", "compose", "-p", project, "images", "--format", "json")
	return cmd.Output()
}

func CaptureImageDigests(ctx context.Context, project string) map[string]string {
	subCtx, cancel := context.WithTimeout(ctx, captureImageDigestsTimeout)
	defer cancel()
	raw, err := composeImagesCmd(subCtx, project)
	if err != nil {
		return nil
	}
	digests, err := parseComposeImagesJSON(raw, project)
	if err != nil {
		return nil
	}
	return digests
}

type composeImage struct {
	ID         string `json:"ID"`
	Repository string `json:"Repository"`
	Tag        string `json:"Tag"`
}

func parseComposeImagesJSON(raw []byte, project string) (map[string]string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	var imgs []composeImage
	if err := json.Unmarshal([]byte(trimmed), &imgs); err != nil {
		return nil, fmt.Errorf("parse compose images json: %w", err)
	}
	out := make(map[string]string, len(imgs))
	for _, im := range imgs {
		if im.Repository == "" || im.ID == "" || strings.HasPrefix(im.Repository, project+"-") {
			continue
		}
		key := im.Repository + ":" + im.Tag
		out[key] = im.ID
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func DiffImageDigests(prior, current map[string]string) []string {
	if len(prior) == 0 || len(current) == 0 {
		return nil
	}
	var changed []string
	for key, was := range prior {
		if now, ok := current[key]; ok && now != was {
			changed = append(changed, key)
		}
	}
	sort.Strings(changed)
	return changed
}
