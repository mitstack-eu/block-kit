// Package reportsender, an optional helper, renders the files with which a server that runs no Kubernetes enrols with mitstack at first boot and posts its own signed report on a timer.
package reportsender

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/helpers/reportproof"
)

const (
	// ReportInterval is how often the timer runs the sender, so it is also how soon a refused enrolment is tried again.
	ReportInterval = 5 * time.Minute
	// ReadinessCheckTimeout is how long the readiness check, and every process it starts, may hold the check's output.
	ReadinessCheckTimeout = time.Minute
	// LongestRetryAfter caps the wait a 429 or 503 may ask for, so a wrong Retry-After cannot hold a server back for days.
	LongestRetryAfter = time.Hour
	// CallTimeout is how long each of a run's two calls to the platform may take.
	CallTimeout = 20 * time.Second
	// RunTimeout is the service unit's TimeoutStartSec, at which systemd ends a run whatever holds it, with a minute for the key and the signing.
	RunTimeout = ReadinessCheckTimeout + 2*CallTimeout + time.Minute

	Kid = "server"

	LibDir             = "/usr/local/lib/mitstack-report"
	ConfigDir          = "/etc/mitstack-report"
	StateDir           = "/var/lib/mitstack-report"
	ConfigFile         = ConfigDir + "/sender.json"
	EnrolmentTokenFile = ConfigDir + "/enrolment-token"
	ReportTokenFile    = StateDir + "/report-token"
	KeyFile            = StateDir + "/report-key.pem"

	unitName = "mitstack-report"
	unitDir  = "/etc/systemd/system"
	// StartCommand is the cloud-init runcmd line that starts the timer once every rendered file is written, closing the config directory to all but root first.
	StartCommand = "chmod 0700 " + ConfigDir + " && systemctl enable --now " + unitName + ".timer"

	senderScript = LibDir + "/send-report.py"
	signScript   = LibDir + "/sign.sh"
	checkScript  = LibDir + "/readiness-check"

	executable = fs.FileMode(0o755)
	rootOnly   = fs.FileMode(0o600)
	rootRuns   = fs.FileMode(0o700)
	readable   = fs.FileMode(0o644)
)

//go:embed scripts/send-report.py
var sendReportScript string

var (
	originRe       = regexp.MustCompile(`^https://[A-Za-z0-9.:-]+$`)
	subscriptionRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	tokenRe        = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{32,512}$`)
)

// Sender is what a server block gives the sender: the enrolment token it minted for the server and the shell command whose printed JSON object becomes the report's state.
type Sender struct {
	EnrolmentToken string
	ReadinessCheck string
}

// File is one file cloud-init writes, as a write_files entry with its permissions.
type File struct {
	Path    string
	Mode    fs.FileMode
	Content string
}

type senderConfig struct {
	Origin                   string `json:"origin"`
	SubscriptionID           string `json:"subscriptionId"`
	Kid                      string `json:"kid"`
	CheckTimeoutSeconds      int    `json:"checkTimeoutSeconds"`
	CallTimeoutSeconds       int    `json:"callTimeoutSeconds"`
	LongestRetryAfterSeconds int    `json:"longestRetryAfterSeconds"`
	EnrolmentTokenFile       string `json:"enrolmentTokenFile"`
	ReportTokenFile          string `json:"reportTokenFile"`
	KeyFile                  string `json:"keyFile"`
	StateDir                 string `json:"stateDir"`
	Sign                     string `json:"sign"`
	ReadinessCheck           string `json:"readinessCheck"`
}

// Render returns the files the server's cloud-init writes, reading the platform's origin and the subscription from the request ctx carries.
func (s Sender) Render(ctx context.Context) ([]File, error) {
	origin, subscription, err := platformOf(ctx)
	if err != nil {
		return nil, fmt.Errorf("report sender: %w", err)
	}
	if err := s.validate(); err != nil {
		return nil, fmt.Errorf("report sender: %w", err)
	}
	config, err := json.MarshalIndent(senderConfig{
		Origin: origin, SubscriptionID: subscription, Kid: Kid,
		CheckTimeoutSeconds: int(ReadinessCheckTimeout / time.Second), CallTimeoutSeconds: int(CallTimeout / time.Second),
		LongestRetryAfterSeconds: int(LongestRetryAfter / time.Second), EnrolmentTokenFile: EnrolmentTokenFile,
		ReportTokenFile: ReportTokenFile, KeyFile: KeyFile, StateDir: StateDir,
		Sign: signScript, ReadinessCheck: checkScript,
	}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("report sender: encode the config: %w", err)
	}
	return []File{
		{Path: senderScript, Mode: executable, Content: sendReportScript},
		{Path: signScript, Mode: executable, Content: reportproof.SignScript},
		{Path: checkScript, Mode: rootRuns, Content: "#!/bin/sh\n" + s.ReadinessCheck + "\n"},
		{Path: ConfigFile, Mode: rootOnly, Content: string(config) + "\n"},
		{Path: EnrolmentTokenFile, Mode: rootOnly, Content: s.EnrolmentToken + "\n"},
		{Path: unitDir + "/" + unitName + ".service", Mode: readable, Content: serviceUnit()},
		{Path: unitDir + "/" + unitName + ".timer", Mode: readable, Content: timerUnit()},
	}, nil
}

func platformOf(ctx context.Context) (origin, subscription string, err error) {
	origin, _, err = events.PlatformFrom(ctx)
	if err != nil {
		return "", "", err
	}
	if !originRe.MatchString(origin) {
		return "", "", fmt.Errorf("the platform's origin %q is not an https origin", origin)
	}
	env, _ := events.EnvelopeFrom(ctx)
	if !subscriptionRe.MatchString(env.SubscriptionID) {
		return "", "", fmt.Errorf("the request's subscription id %q is not 1 to 128 letters, digits, dots, underscores and hyphens", env.SubscriptionID)
	}
	return origin, env.SubscriptionID, nil
}

func (s Sender) validate() error {
	switch {
	case !tokenRe.MatchString(s.EnrolmentToken):
		return errors.New("the enrolment token is not 32 to 512 letters, digits and the characters ._~+/=-")
	case strings.TrimSpace(s.ReadinessCheck) == "" || strings.ContainsRune(s.ReadinessCheck, 0):
		return errors.New("the readiness check is empty or holds a NUL byte")
	}
	return nil
}

func serviceUnit() string {
	return "[Unit]\nDescription=Send this server's signed report to mitstack\nWants=network-online.target\nAfter=network-online.target\n\n" +
		"[Service]\nType=oneshot\nTimeoutStartSec=" + strconv.Itoa(int(RunTimeout/time.Second)) + "s\n" +
		"ExecStart=/usr/bin/python3 -I " + senderScript + " " + ConfigFile + "\n"
}

func timerUnit() string {
	return fmt.Sprintf("[Unit]\nDescription=Send this server's signed report to mitstack on a timer\n\n"+
		"[Timer]\nOnActiveSec=1s\nOnUnitActiveSec=%ds\n\n[Install]\nWantedBy=timers.target\n", int(ReportInterval/time.Second))
}
