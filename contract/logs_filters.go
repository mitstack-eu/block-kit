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

// The filters a log-values request may list the values of, and the most values it answers.
const (
	LogValuesNode    = "node"
	LogValuesService = "service"
	MaxLogValues     = 1000
)

// LogsFailedAtStore is what a failed logs or log-values answer's failedAt names when the block's log store failed it.
const LogsFailedAtStore = "store"

const (
	maxNamespaceLength = 63
	maxPodLength       = 253
	maxNodeLength      = 253
	maxServiceLength   = 63
)

var (
	namespaceName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	podName       = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
)

// LogsFilters narrows a logs or log-values request, a zero field being a filter left out; Node keeps one node's lines, its pods' included, and Service those of one service a node runs outside any pod.
type LogsFilters struct {
	Namespace string    `json:"namespace,omitempty"`
	Pod       string    `json:"pod,omitempty"`
	Node      string    `json:"node,omitempty"`
	Service   string    `json:"service,omitempty"`
	Since     time.Time `json:"since,omitzero"`
	Until     time.Time `json:"until,omitzero"`
	Contains  string    `json:"contains,omitempty"`
	Limit     int       `json:"limit,omitempty"`
	// own is the JSON object of the filters sent that LogsFilters has no field for, declared or not, kept as text so two LogsFilters compare with ==.
	own string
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
	if !leftOutOrShaped(f.Node, maxNodeLength, podName) {
		return fmt.Errorf("contract: envelope field %q must be a Kubernetes node name of at most %d lowercase letters, digits, hyphens and dots",
			"filters.node", maxNodeLength)
	}
	if !leftOutOrShaped(f.Service, maxServiceLength, namespaceName) {
		return fmt.Errorf("contract: envelope field %q must be a service name of at most %d lowercase letters, digits and hyphens, starting and ending with a letter or digit",
			"filters.service", maxServiceLength)
	}
	if err := checkText("filters.contains", f.Contains, MaxLogsContains); err != nil {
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

func checkText(field, text string, maxLength int) error {
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > maxLength {
		return fmt.Errorf("contract: envelope field %q must be UTF-8 text of at most %d characters", field, maxLength)
	}
	for _, r := range text {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return fmt.Errorf("contract: envelope field %q must hold no control, format or line-breaking character, such as a newline", field)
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

func (f LogsFilters) Lines() int {
	if f.Limit == 0 {
		return MaxLogsLines
	}
	return f.Limit
}
