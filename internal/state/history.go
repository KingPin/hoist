package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type Attempt struct {
	At                                                                                            time.Time
	Target, Image, Previous, Candidate, OldVersion, NewVersion, Result, Recovery, Health, Failure string
	DurationMS                                                                                    int64
}
type Retained struct {
	ID string
	At time.Time
}
type History struct {
	Attempts              []Attempt
	Retained              []Retained
	FirstSeen, LastUpdate time.Time
	Observed              string
	LastSuccess           *Attempt
}

func (h *History) Add(a Attempt) {
	h.Attempts = append(h.Attempts, a)
	if n := len(h.Attempts); n > 100 {
		h.Attempts = h.Attempts[n-100:]
	}
	if a.Result == "updated" || a.Result == "manual_rollback" {
		h.LastUpdate = a.At
		h.LastSuccess = &a
	}
}

func (h History) Write(dir, key string) error {
	return write(dir, filepath.Join(dir, "history-"+key+".json"), h)
}
func ReadHistory(dir, key string) (History, error) {
	var h History
	path := filepath.Join(dir, "history-"+key+".json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return h, err
	}
	if !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return h, errors.New("invalid history file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return h, err
	}
	err = json.Unmarshal(data, &h)
	return h, err
}
func Attempts(dir string) ([]Attempt, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	out := []Attempt{}
	for _, e := range entries {
		key, ok := strings.CutPrefix(e.Name(), "history-")
		if !ok {
			continue
		}
		key, ok = strings.CutSuffix(key, ".json")
		if !ok {
			continue
		}
		h, err := ReadHistory(dir, key)
		if err != nil {
			return nil, err
		}
		out = append(out, h.Attempts...)
	}
	slices.SortFunc(out, func(a, b Attempt) int { return b.At.Compare(a.At) })
	return out, nil
}
