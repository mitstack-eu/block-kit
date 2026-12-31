package statesender

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// precision is the finest step of time both forms and mitstack keep.
const precision = time.Microsecond

type times struct {
	Accepted time.Time `json:"accepted,omitzero"`
	// Counts is the newest time mitstack may have stored, so also one it answered with a 5xx or not at all.
	Counts time.Time `json:"counts,omitzero"`
	// issued is the newest time given out, sent or not.
	issued time.Time
}

// next is the wall clock's time, or the first one after the newest issued when the clock is not past that.
func (t *times) next(wall time.Time) time.Time {
	wall = wall.UTC().Truncate(precision)
	if !wall.After(t.issued) {
		wall = t.issued.Add(precision)
	}
	t.issued = wall
	return wall
}

func readTimes(path string) (times, error) {
	var kept times
	if path == "" {
		return kept, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return kept, nil
	}
	if err != nil {
		return kept, fmt.Errorf("statesender: the time file cannot be read: %w", err)
	}
	if err := json.Unmarshal(raw, &kept); err != nil {
		return kept, fmt.Errorf("statesender: the time file %s holds no times: %w", path, err)
	}
	return kept, nil
}

func writeTimes(path string, kept times) error {
	raw, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	next := path + ".tmp"
	if err := writeSynced(next, raw); err != nil {
		return err
	}
	return os.Rename(next, path)
}

// writeSynced writes through to the disk, since a power loss after the rename would otherwise leave an empty file.
func writeSynced(path string, raw []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	return errors.Join(err, f.Sync(), f.Close())
}
