package main

import (
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"
)

// Keep history separate from the public summary and the checkout. A single
// append writes a complete record even with concurrent local invocations.
type timing struct {
	Started   time.Time        `json:"started_at"`
	Revision  string           `json:"revision,omitempty"`
	Platform  string           `json:"platform"`
	GoVersion string           `json:"go_version"`
	SliceMS   map[string]int64 `json:"slice_ms"`
	summary
	ElapsedMS int64 `json:"elapsed_ms"`
	Dirty     bool  `json:"dirty"`
	LinuxSoak bool  `json:"linux_soak,omitempty"`
}

func historyPath() (string, error) {
	if path := os.Getenv("GRAIL_VERIFY_HISTORY"); path != "" {
		return path, nil
	}
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "verify.jsonl"), nil
}

func stateDir() (string, error) {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "grail"), nil
}

func recordTiming(start time.Time, result summary) error {
	if os.Getenv("GRAIL_VERIFY_INNER") == "1" {
		return nil
	}
	path, err := historyPath()
	if err != nil {
		return err
	}
	elapsed, err := time.ParseDuration(result.Elapsed)
	if err != nil {
		return err
	}
	entry := timing{summary: result, Started: start.UTC(), Platform: runtime.GOOS + "/" + runtime.GOARCH, GoVersion: runtime.Version(), ElapsedMS: elapsed.Milliseconds()}
	entry.LinuxSoak = result.Tier == "discovery" || result.Tier == "deep" || result.Tier == "release" || os.Getenv("GRAIL_VERIFY_LINUX") == "1"
	entry.SliceMS = make(map[string]int64, len(result.Slices))
	for _, slice := range result.Slices {
		duration, parseErr := time.ParseDuration(slice.Elapsed)
		if parseErr != nil {
			return parseErr
		}
		entry.SliceMS[slice.Name] = duration.Milliseconds()
	}
	entry.buildMetadata()
	return appendTiming(path, entry)
}

func (entry *timing) buildMetadata() {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				entry.Revision = setting.Value
			case "vcs.modified":
				entry.Dirty = setting.Value == "true"
			}
		}
	}

}

func appendTiming(path string, entry timing) error {
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600) //nolint:gosec // The local user selects the history path.
	if err != nil {
		return err
	}
	_, writeErr := file.Write(append(data, '\n'))
	return errors.Join(writeErr, file.Close())
}
