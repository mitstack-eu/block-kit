package contract

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// ReachDefaultPort is the port of a spec.reaches entry that names none.
const ReachDefaultPort = 443

// reachForbiddenPort is never admitted, since an operator opens no SSH connection.
const reachForbiddenPort = 22

const (
	reachMaxHostLength  = 253
	reachMaxLabelLength = 63
	reachMaxPort        = 65535
	wholeNameMarker     = "name"
)

var (
	reachLabelPattern       = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	reachHostPattern        = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	reachPlaceholderPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,62}$`)
	reachPortPattern        = regexp.MustCompile(`^[1-9][0-9]*$`)
)

// ReachTemplate is one parsed spec.reaches entry, whose Labels are nil for a whole-name template.
type ReachTemplate struct {
	Labels []ReachLabel
	// WholeName names the placeholder of a whole-name template, which a setting a person types fills with a full host.
	WholeName string
	Port      int
}

// ReachLabel is one label of a template: a fixed label, or a placeholder that one DNS label fills.
type ReachLabel struct {
	Literal     string
	Placeholder string
}

// IsReachLabel reports whether value fills a placeholder: one lowercase DNS label, so never a dot, a `*` or an address.
func IsReachLabel(value string) bool { return reachLabelPattern.MatchString(value) }

// Handover is the body of a reach admission, naming the host an operator is about to call and, under Outputs, each value its provider made while the operation runs, keyed by the output name the block declares.
type Handover struct {
	Host    string            `json:"host"`
	Port    int               `json:"port"`
	Outputs map[string]string `json:"outputs,omitempty"`
}

// IsReachHost reports whether a copy may reach host on port: an exact lowercase DNS name of two or more labels whose
// last starts with a letter, on a TCP port other than 22.
func IsReachHost(host string, port int) bool {
	return len(host) <= reachMaxHostLength && reachHostPattern.MatchString(host) &&
		port >= 1 && port <= reachMaxPort && port != reachForbiddenPort
}

// Admits reports whether t names host on port: a whole-name placeholder takes any exact host, and otherwise each fixed
// label must match and each placeholder take one DNS label, which IsReachHost already holds every label of host to.
func (t ReachTemplate) Admits(host string, port int) bool {
	if port != t.Port || !IsReachHost(host, port) {
		return false
	}
	if t.WholeName != "" {
		return true
	}
	labels := strings.Split(host, ".")
	if len(labels) != len(t.Labels) {
		return false
	}
	for i, label := range t.Labels {
		if label.Placeholder == "" && label.Literal != labels[i] {
			return false
		}
	}
	return true
}

// ParseReachTemplate reads entry as one exact host and optional port, refusing each form that names more or no host.
func ParseReachTemplate(entry string) (ReachTemplate, error) {
	if err := refuseNonHostForms(entry); err != nil {
		return ReachTemplate{}, err
	}
	host, port, err := splitReachPort(entry)
	if err != nil {
		return ReachTemplate{}, err
	}
	if err := checkPlaceholderBraces(host); err != nil {
		return ReachTemplate{}, err
	}
	labels := strings.Split(host, ".")
	if len(labels) == 1 {
		if name, whole := wholeNamePlaceholder(labels[0]); whole {
			return ReachTemplate{WholeName: name, Port: port}, nil
		}
	}
	parsed, err := parseReachLabels(host, labels)
	if err != nil {
		return ReachTemplate{}, err
	}
	return ReachTemplate{Labels: parsed, Port: port}, nil
}

func refuseNonHostForms(entry string) error {
	switch {
	case entry == "":
		return fmt.Errorf("the entry is empty, and an entry names one host")
	case strings.Contains(entry, "://"):
		return fmt.Errorf("%q carries a scheme; an entry names a host and an optional port alone", entry)
	case strings.Contains(entry, "/"):
		if _, _, err := net.ParseCIDR(entry); err == nil {
			return fmt.Errorf("%q is an IP range; an entry names one host by its DNS name", entry)
		}
		return fmt.Errorf("%q carries a path; an entry names a host and an optional port alone", entry)
	case isAddress(entry):
		return fmt.Errorf("%q is an IP address; an entry names one host by its DNS name", entry)
	case strings.Contains(entry, "*"):
		return fmt.Errorf("%q holds a wildcard; an entry names one exact host", entry)
	}
	return nil
}

func isAddress(entry string) bool {
	if net.ParseIP(entry) != nil {
		return true
	}
	host, _, err := net.SplitHostPort(entry)
	return err == nil && net.ParseIP(host) != nil
}

// splitReachPort splits entry at its last colon outside a placeholder.
func splitReachPort(entry string) (string, int, error) {
	depth, colon := 0, -1
	for i, c := range entry {
		switch {
		case c == '{':
			depth++
		case c == '}':
			depth--
		case c == ':' && depth == 0:
			colon = i
		}
	}
	if colon < 0 {
		return entry, ReachDefaultPort, nil
	}
	host, text := entry[:colon], entry[colon+1:]
	if host == "" {
		return "", 0, fmt.Errorf("%q names an empty host before its port", entry)
	}
	port, err := strconv.Atoi(text)
	switch {
	case err != nil || !reachPortPattern.MatchString(text):
		return "", 0, fmt.Errorf("%q names port %q, which is not a number from 1 to 65535 in plain digits without a leading zero", entry, text)
	case port == reachForbiddenPort:
		return "", 0, fmt.Errorf("%q names port 22, which is never admitted, since an operator opens no SSH connection", entry)
	case port < 1 || port > reachMaxPort:
		return "", 0, fmt.Errorf("%q names port %d, which is outside 1 to 65535", entry, port)
	}
	return host, port, nil
}

// checkPlaceholderBraces refuses a placeholder left open or nested, and a placeholder name that is not a param or
// output name, before the host is split at its dots.
func checkPlaceholderBraces(host string) error {
	rest := host
	for {
		open := strings.IndexAny(rest, "{}")
		if open < 0 {
			return nil
		}
		if rest[open] == '}' {
			return fmt.Errorf("%q closes a placeholder it never opened", host)
		}
		end := strings.IndexAny(rest[open+1:], "{}")
		if end < 0 || rest[open+1+end] == '{' {
			return fmt.Errorf("%q leaves a placeholder open", host)
		}
		inner := rest[open+1 : open+1+end]
		name, marker, marked := strings.Cut(inner, ":")
		if !reachPlaceholderPattern.MatchString(name) {
			return fmt.Errorf("%q holds the placeholder name %q, which must be a param or output name: a letter, then up to 62 "+
				"letters, digits, underscores and hyphens", host, name)
		}
		if marked && marker != wholeNameMarker {
			return fmt.Errorf("%q marks a placeholder %q; the one marker is %q, for a whole-name placeholder", host, marker, wholeNameMarker)
		}
		rest = rest[open+1+end+1:]
	}
}

func wholeNamePlaceholder(label string) (string, bool) {
	inner, ok := placeholderOf(label)
	if !ok {
		return "", false
	}
	name, marker, marked := strings.Cut(inner, ":")
	return name, marked && marker == wholeNameMarker
}

func placeholderOf(label string) (string, bool) {
	if !strings.HasPrefix(label, "{") || !strings.HasSuffix(label, "}") || strings.Count(label, "{") != 1 {
		return "", false
	}
	return label[1 : len(label)-1], true
}

// parseReachLabels holds host to two or more labels, a registered domain after its last placeholder and the length a
// DNS name allows.
func parseReachLabels(host string, labels []string) ([]ReachLabel, error) {
	if len(labels) < 2 {
		return nil, fmt.Errorf("%q is a name of one label; a host is a DNS name of two or more labels", host)
	}
	if len(host) > reachMaxHostLength {
		return nil, fmt.Errorf("%q is longer than the 253 characters a DNS name holds", host)
	}
	parsed := make([]ReachLabel, 0, len(labels))
	lastPlaceholder := -1
	for i, label := range labels {
		l, err := parseReachLabel(host, label)
		if err != nil {
			return nil, err
		}
		if l.Placeholder != "" {
			lastPlaceholder = i
		}
		parsed = append(parsed, l)
	}
	if lastPlaceholder >= 0 {
		if err := checkRegisteredTail(host, labels[lastPlaceholder+1:]); err != nil {
			return nil, err
		}
	}
	if last := parsed[len(parsed)-1].Literal; last != "" && (last[0] < 'a' || last[0] > 'z') {
		return nil, fmt.Errorf("%q ends in the label %q, which must start with a letter, so the name is never an address", host, last)
	}
	return parsed, nil
}

// checkRegisteredTail refuses a template whose fixed labels after its last placeholder are no longer than their public
// suffix, a name under which anyone may register a domain, so the template would name hosts of many owners.
func checkRegisteredTail(host string, tail []string) error {
	if len(tail) == 0 {
		return fmt.Errorf("%q ends in a placeholder, so it would name hosts under any domain; "+
			"put a registered domain such as \"example.com\" after the last placeholder", host)
	}
	fixed := strings.Join(tail, ".")
	suffix := icannSuffix(fixed)
	if len(tail) > strings.Count(suffix, ".")+1 {
		return nil
	}
	return fmt.Errorf("%q keeps only %q after its last placeholder, a public suffix under which anyone may register a "+
		"name, so it would name hosts of many owners; put a registered domain such as %q after the last placeholder",
		host, suffix, "example."+fixed)
}

// icannSuffix returns the public suffix of name that ICANN manages, skipping a suffix a provider lists for its own
// tenants, so a provider-hosted name keeps that provider's domain as its registered part.
func icannSuffix(name string) string {
	suffix, icann := publicsuffix.PublicSuffix(name)
	for !icann {
		_, parent, found := strings.Cut(suffix, ".")
		if !found {
			return suffix
		}
		suffix, icann = publicsuffix.PublicSuffix(parent)
	}
	return suffix
}

// OnSharedProviderDomain reports whether host is or lies under a private-section suffix, failing closed outside the kit's reach-label form.
func OnSharedProviderDomain(host string) bool {
	name := strings.Map(lowerASCII, strings.TrimSuffix(host, "."))
	if name == "" || net.ParseIP(name) != nil {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if !IsReachLabel(label) {
			return true
		}
	}
	suffix, icann := publicsuffix.PublicSuffix(name)
	return !icann && strings.Contains(suffix, ".")
}

func lowerASCII(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + 'a' - 'A'
	}
	return r
}

func parseReachLabel(host, label string) (ReachLabel, error) {
	if label == "" {
		return ReachLabel{}, fmt.Errorf("%q holds an empty label, so it names a suffix or ends in a dot rather than one host", host)
	}
	if strings.ContainsAny(label, "{}") {
		inner, ok := placeholderOf(label)
		if !ok {
			return ReachLabel{}, fmt.Errorf("%q mixes a placeholder with text in the label %q; a placeholder fills a whole label", host, label)
		}
		if _, marked := wholeNamePlaceholder(label); marked {
			return ReachLabel{}, fmt.Errorf("%q puts a whole-name placeholder beside other labels; it stands alone as the host", host)
		}
		return ReachLabel{Placeholder: inner}, nil
	}
	switch {
	case strings.ToLower(label) != label:
		return ReachLabel{}, fmt.Errorf("%q holds the label %q with a capital letter; a host is written in lowercase", host, label)
	case len(label) > reachMaxLabelLength:
		return ReachLabel{}, fmt.Errorf("%q holds a label longer than the 63 characters a DNS label holds", host)
	case !reachLabelPattern.MatchString(label):
		return ReachLabel{}, fmt.Errorf("%q holds %q, which is not a DNS label of letters, digits and inner hyphens", host, label)
	}
	return ReachLabel{Literal: label}, nil
}

// checkReaches refuses an entry naming a host and port an earlier entry names, however each writes its port.
func checkReaches(entries []string) error {
	seen := make(map[string]int, len(entries))
	for i, entry := range entries {
		if _, err := ParseReachTemplate(entry); err != nil {
			return fmt.Errorf("spec.reaches[%d]: %w", i, err)
		}
		host, port, _ := splitReachPort(entry)
		key := host + ":" + strconv.Itoa(port)
		if j, ok := seen[key]; ok {
			return fmt.Errorf("spec.reaches[%d]: %q names the host and port of spec.reaches[%d], and a host appears once in a block", i, entry, j)
		}
		seen[key] = i
	}
	return nil
}
