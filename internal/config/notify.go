package config

import (
	"errors"
	"slices"
	"strings"
)

func ValidatePolicies(raw string) error {
	_, err := NotifyPolicies(raw)
	return err
}

func NotifyPolicies(raw string) (map[string]string, error) {
	out := map[string]string{}
	if raw == "" {
		return out, nil
	}
	channels := strings.Fields("discord generic slack telegram gotify ntfy teams matrix script")
	for _, pair := range strings.Split(raw, ",") {
		ch, mode, _ := strings.Cut(strings.TrimSpace(pair), ":")
		if !slices.Contains(channels, ch) || out[ch] != "" || (mode != "all" && mode != "failures" && mode != "off") {
			return nil, errors.New("expected unique channel:all, channel:failures or channel:off in NOTIFY_POLICIES")
		}
		out[ch] = mode
	}
	return out, nil
}
