package jobrun

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// ValidQueue checks a concrete destination. Only a selector may contain a star.
func ValidQueue(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && !strings.ContainsAny(name, "*\x00") && utf8.ValidString(name)
}

// ValidOverride also accepts the empty retry destination, which keeps the current queue.
func ValidOverride(name string) bool {
	return name == "" || ValidQueue(name)
}

// SelectQueues sorts the supplied names in place. Prefixes expand in
// lexical order, with the first occurrence of each queue winning.
func SelectQueues(patterns, names []string) (ordered []string, global bool, err error) {
	global = len(patterns) == 0
	slices.Sort(names)
	if err := validateHandlers(names); err != nil {
		return nil, false, err
	}
	seen := make(map[string]bool)
	for _, raw := range patterns {
		p := strings.TrimSpace(raw)
		if p == "*" {
			global = true
			continue
		}
		prefix, partial := strings.CutSuffix(p, "*")
		if p == "" || strings.Contains(prefix, "*") {
			return nil, false, fmt.Errorf("job: invalid pattern %q", raw)
		}
		matched := false
		for _, name := range names {
			if name != prefix && (!partial || !strings.HasPrefix(name, prefix)) {
				continue
			}
			matched = true
			if seen[name] {
				continue
			}
			ordered = append(ordered, name)
			seen[name] = true
		}
		if !matched {
			return nil, false, fmt.Errorf("job: no registered queue matches %q", raw)
		}
	}
	if global {
		ordered = names
	}
	if len(ordered) == 0 {
		return nil, false, errors.New("job: no registered queues")
	}
	return ordered, global, nil
}

func validateHandlers(names []string) error {
	for i, name := range names {
		if !ValidQueue(name) {
			return fmt.Errorf("job: invalid handler for %q", name)
		}
		if i > 0 && names[i-1] == name {
			return fmt.Errorf("job: duplicate handler for %q", name)
		}
	}
	return nil
}
