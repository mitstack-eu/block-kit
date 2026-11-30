package contract

import (
	"fmt"
	"regexp"
	"time"
	"unicode"
	"unicode/utf8"
)

// The bounds a logs read keeps, as the platform's decision record on reading a cluster's logs sets them.
const (
	DefaultLogsWindow = 15 * time.Minute
	MaxLogsWindow     = 24 * time.Hour
	MaxLogsLines      = 1000
	MaxLogsContains   = 256
)

const (
	maxNamespaceLength = 63
	maxPodLength       = 253
)

var (
	namespaceName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	podName       = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
)

// LogsFilters narrows a logs request to the lines a person asked for, and a zero field is a filter left out; Check holds each to its bound, and Window and Lines fill what was left out.
type LogsFilters struct {
	Namespace string    `json:"namespace,omitempty"`
	Pod       string    `json:"pod,omitempty"`
	Since     time.Time `json:"since,omitzero"`
	Until     time.Time `json:"until,omitzero"`
	Contains  string    `json:"contains,omitempty"`
	Limit     int       `json:"limit,omitempty"`
}

// Check refuses a filter outside its bound, naming the filter and never its value, so a refusal is safe to log; clockSkew is how far an until may run ahead of now, for the drift between the sender's clock and the reader's.
func (f LogsFilters) Check(now time.Time, clockSkew time.Duration) error {
	if !leftOutOrShaped(f.Namespace, maxNamespaceLength, namespaceName) {
		return fmt.Errorf("contract: envelope field %q must be a Kubernetes name of at most %d lowercase letters, digits and hyphens, starting and ending with a letter or digit",
			"filters.namespace", maxNamespaceLength)
	}
	if !leftOutOrShaped(f.Pod, maxPodLength, podName) {
		return fmt.Errorf("contract: envelope field %q must be a Kubernetes object name of at most %d lowercase letters, digits, hyphens and dots",
			"filters.pod", maxPodLength)
	}
	if err := checkContains(f.Contains); err != nil {
		return err
	}
	if f.Limit < 0 || f.Limit > MaxLogsLines {
		return fmt.Errorf("contract: envelope field %q must be a whole number from 1 to %d", "filters.limit", MaxLogsLines)
	}
	return f.checkWindow(now, clockSkew)
}

func leftOutOrShaped(name string, maxLength int, shape *regexp.Regexp) bool {
	return name == "" || (len(name) <= maxLength && shape.MatchString(name))
}

func checkContains(text string) error {
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > MaxLogsContains {
		return fmt.Errorf("contract: envelope field %q must be UTF-8 text of at most %d characters", "filters.contains", MaxLogsContains)
	}
	for _, r := range text {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return fmt.Errorf("contract: envelope field %q must hold no control, format or line-breaking character, such as a newline", "filters.contains")
		}
	}
	return nil
}

func (f LogsFilters) checkWindow(now time.Time, clockSkew time.Duration) error {
	if !f.Until.IsZero() && f.Until.After(now.Add(clockSkew)) {
		return fmt.Errorf("contract: envelope field %q must not be later than now", "filters.until")
	}
	if f.Since.IsZero() {
		return nil
	}
	_, until := f.Window(now)
	if !f.Since.Before(until) {
		return fmt.Errorf("contract: envelope field %q must be before until", "filters.since")
	}
	longest := MaxLogsWindow
	if f.Until.IsZero() {
		// The sender measured since against its own clock, which may run the skew behind this one.
		longest += clockSkew
	}
	if until.Sub(f.Since) > longest {
		return fmt.Errorf("contract: envelope field %q must be at most %d hours before until", "filters.since", int(MaxLogsWindow.Hours()))
	}
	return nil
}

// Window is the span the filters ask for: until defaults to now, and since to DefaultLogsWindow before until.
func (f LogsFilters) Window(now time.Time) (since, until time.Time) {
	until = f.Until
	if until.IsZero() {
		until = now
	}
	since = f.Since
	if since.IsZero() {
		since = until.Add(-DefaultLogsWindow)
	}
	return since, until
}

// Lines is the most lines the filters ask for, MaxLogsLines when they set no limit.
func (f LogsFilters) Lines() int {
	if f.Limit == 0 {
		return MaxLogsLines
	}
	return f.Limit
}
