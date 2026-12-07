package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"time"
)

// Exception lets one finding of one rule on one object pass until its expiry, with the reason and the proof that it cannot be fixed yet.
type Exception struct {
	Rule    string `json:"rule"`
	Object  string `json:"object"`
	Reason  string `json:"reason"`
	Proof   string `json:"proof"`
	Expires string `json:"expires"`
}

var exceptionFields = []string{"rule", "object", "reason", "proof", "expires"}

// silenceable lists the rule prefixes of the scanners an exception may name.
var silenceable = []string{"gitleaks:", "osv:", "govulncheck:", "trivy:", "semgrep:", "zizmor:"}

// parseExceptions reads the one shape security/exceptions.yaml may take, refusing anything else so no entry is read differently from how it was written.
func parseExceptions(raw []byte) ([]Exception, error) {
	var (
		out     []Exception
		current map[string]string
		started bool
	)
	finish := func() error {
		if current == nil {
			return nil
		}
		out = append(out, Exception{Rule: current["rule"], Object: current["object"], Reason: current["reason"], Proof: current["proof"], Expires: current["expires"]})
		current = nil
		return nil
	}
	for i, line := range strings.Split(string(raw), "\n") {
		n := i + 1
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if strings.Contains(indent, "\t") {
			return nil, fmt.Errorf("line %d is indented with a tab", n)
		}
		if !started {
			key, value, _ := strings.Cut(trimmed, ":")
			if indent != "" || key != "exceptions" {
				return nil, fmt.Errorf("line %d: the top-level key %q is not exceptions", n, key)
			}
			if v := strings.TrimSpace(value); v != "" && v != "[]" {
				return nil, fmt.Errorf("line %d: exceptions holds %q instead of a list", n, v)
			}
			started = true
			continue
		}
		var body string
		switch {
		case len(indent) == 2 && strings.HasPrefix(trimmed, "- "):
			if err := finish(); err != nil {
				return nil, err
			}
			current = map[string]string{}
			body = strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
		case len(indent) == 4 && current != nil:
			body = trimmed
		default:
			return nil, fmt.Errorf("line %d does not continue an exception entry: %q", n, trimmed)
		}
		key, value, found := strings.Cut(body, ":")
		if !found {
			return nil, fmt.Errorf("line %d holds no key: %q", n, body)
		}
		if !isExceptionField(key) {
			return nil, fmt.Errorf("line %d: an exception holds no key %q; it holds %s", n, key, strings.Join(exceptionFields, ", "))
		}
		if _, twice := current[key]; twice {
			return nil, fmt.Errorf("line %d: the key %s is given twice in one exception", n, key)
		}
		value = unquote(strings.TrimSpace(value))
		if value == "" {
			return nil, fmt.Errorf("line %d: %s holds no single-line value", n, key)
		}
		current[key] = value
	}
	if err := finish(); err != nil {
		return nil, err
	}
	return out, nil
}

func isExceptionField(key string) bool {
	for _, f := range exceptionFields {
		if f == key {
			return true
		}
	}
	return false
}

func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		return v[1 : len(v)-1]
	}
	return v
}

// validateExceptions returns one error per invalid entry.
func validateExceptions(entries []Exception, today time.Time) []error {
	var errs []error
	for _, e := range entries {
		if err := validateException(e, today); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func validateException(e Exception, today time.Time) error {
	name := e.Rule
	if name == "" {
		name = "an exception on " + e.Object
	}
	values := map[string]string{"rule": e.Rule, "object": e.Object, "reason": e.Reason, "proof": e.Proof, "expires": e.Expires}
	for _, f := range exceptionFields {
		if strings.TrimSpace(values[f]) == "" {
			return fmt.Errorf("%s: no %s", name, f)
		}
	}
	if !hasSilenceablePrefix(e.Rule) {
		return fmt.Errorf("%s: the rule names no scanner an exception can silence (%s)", name, strings.Join(silenceable, " "))
	}
	if proof, err := url.Parse(e.Proof); err != nil || proof.Scheme != "https" || proof.Host == "" {
		return fmt.Errorf("%s: the proof %q is no https link to a host", name, e.Proof)
	}
	expires, err := time.Parse(time.DateOnly, e.Expires)
	if err != nil {
		return fmt.Errorf("%s: expires %q is no YYYY-MM-DD date", name, e.Expires)
	}
	if expires.Before(today) {
		return fmt.Errorf("%s on %s expired on %s", name, e.Object, e.Expires)
	}
	return nil
}

func hasSilenceablePrefix(rule string) bool {
	for _, p := range silenceable {
		if strings.HasPrefix(rule, p) && len(rule) > len(p) {
			return true
		}
	}
	return false
}

// loadExceptions reads and validates the file; a missing file holds no exception.
func loadExceptions(path string, today time.Time) ([]Exception, []error, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	entries, err := parseExceptions(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	return entries, validateExceptions(entries, today), nil
}

func parseToday(value string) (time.Time, error) {
	if value == "" {
		now := time.Now().UTC()
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC), nil
	}
	return time.Parse(time.DateOnly, value)
}

func runExceptions(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("exceptions", stderr)
	file := fs.String("file", "security/exceptions.yaml", "the exceptions file")
	todayFlag := fs.String("today", "", "the date expiries are judged against, by default today in UTC")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	today, err := parseToday(*todayFlag)
	if err != nil {
		fmt.Fprintf(stderr, "securitygate exceptions: -today: %v\n", err)
		return 2
	}
	entries, invalid, err := loadExceptions(*file, today)
	if err != nil {
		fmt.Fprintf(stderr, "securitygate exceptions: %v\n", err)
		return 2
	}
	for _, e := range invalid {
		fmt.Fprintf(stdout, "FAIL: %s: %v\n", *file, e)
	}
	if len(invalid) > 0 {
		return 1
	}
	fmt.Fprintf(stdout, "ok: %s holds %d valid exception(s)\n", *file, len(entries))
	return 0
}
