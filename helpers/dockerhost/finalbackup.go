package dockerhost

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/observe"
)

const (
	finalRequestPrefix = "final-"
	backupUploaded     = "uploaded"
)

// LongestBackup is the most time a backup is assumed to take, an hour to write it, which the host enforces, and an hour to upload it, which it does not.
const LongestBackup = 2 * time.Hour

// FinalBackup is a block's wait, on an unsubscribe, for the host to upload a last backup of what the block keeps there.
type FinalBackup struct {
	App, Block string
	// Kept names what stays on the host until the upload, such as "shop's database".
	Kept string
	Now  time.Time
	// MaxAge, when set, replaces an uploaded backup started longer ago, which misses what was written since, so it must exceed LongestBackup; 0 accepts any.
	MaxAge time.Duration
	// Held reads the backup request the app's directory holds, "" when none; Ask commits a new one there.
	Held func(context.Context) (string, error)
	Ask  func(context.Context, string) error
}

type finalBackupParts struct {
	Host struct {
		Volumes []struct {
			App   string `json:"app"`
			Block string `json:"block"`
		} `json:"volumes"`
		Backups struct {
			Runs []struct {
				App     string `json:"app"`
				Block   string `json:"block"`
				Result  string `json:"result"`
				Request string `json:"request"`
				At      string `json:"at"`
			} `json:"runs"`
			Error *string `json:"error"`
		} `json:"backups"`
	} `json:"host"`
}

// Done reports true once the host's newest report names the final backup uploaded, asking for one first, and at once when the host never made a volume of this block, since that holds nothing.
func (f FinalBackup) Done(ctx context.Context, api observe.NodeReportsAPI, d contract.Desired, hostSubscription string) (bool, error) {
	report, found, err := NewestReport(ctx, api, d, hostSubscription)
	if err != nil {
		return false, err
	}
	if !found {
		return false, handler.Wait("the host has sent no node report, so %s is kept until one shows its final backup", f.Kept)
	}
	var parts finalBackupParts
	if err := report.Decode(&parts); err != nil {
		return false, fmt.Errorf("decoding the host's newest node report: %w", err)
	}
	if !f.holdsData(parts) {
		return true, nil
	}
	return f.uploaded(ctx, parts)
}

// DoneByFacts answers what Done does from the host's fact of its volumes and, when it holds one of this block, the fact of the app's backups; a fact it cannot read is a wait that asks for no backup.
func (f FinalBackup) DoneByFacts(ctx context.Context, host HostFacts) (bool, error) {
	var parts finalBackupParts
	if err := f.readInto(ctx, host, volumesMember, &parts); err != nil {
		return false, err
	}
	if !f.holdsData(parts) {
		return true, nil
	}
	if err := f.readInto(ctx, host, backupsMember(f.App), &parts); err != nil {
		return false, err
	}
	return f.uploaded(ctx, parts)
}

func (f FinalBackup) readInto(ctx context.Context, host HostFacts, m hostMember, parts *finalBackupParts) error {
	report, err := host.read(ctx, m)
	if err == nil {
		err = report.Decode(parts)
	}
	if err != nil {
		return fmt.Errorf("%s is kept until the host shows its final backup: %w", f.Kept, err)
	}
	return nil
}

// uploaded judges the final backup of a volume the host holds, and asks for one first.
func (f FinalBackup) uploaded(ctx context.Context, parts finalBackupParts) (bool, error) {
	if reason := parts.Host.Backups.Error; reason != nil {
		return false, fmt.Errorf("the host reports %q, so %s cannot be backed up before its removal, and nothing was removed", *reason, f.Kept)
	}
	request, err := f.request(ctx)
	if err != nil || request == "" {
		return false, err
	}
	return f.judge(ctx, parts, request)
}

func (f FinalBackup) holdsData(parts finalBackupParts) bool {
	for _, v := range parts.Host.Volumes {
		if v.App == f.App && v.Block == f.Block {
			return true
		}
	}
	return false
}

// request is the final backup the directory already asks for, or "" with a Waiting error once it has asked for a new one.
func (f FinalBackup) request(ctx context.Context) (string, error) {
	held, err := f.Held(ctx)
	if err != nil {
		return "", err
	}
	if request := strings.TrimSpace(held); strings.HasPrefix(request, finalRequestPrefix) {
		return request, nil
	}
	return "", f.askAnew(ctx)
}

func (f FinalBackup) askAnew(ctx context.Context) error {
	request := finalRequestPrefix + strconv.FormatInt(f.Now.Unix(), 10)
	if err := f.Ask(ctx, request); err != nil {
		return err
	}
	return handler.Wait("asked the host for the final backup %s of %s, which is kept until the host uploads it", request, f.Kept)
}

func (f FinalBackup) judge(ctx context.Context, parts finalBackupParts, request string) (bool, error) {
	for _, run := range parts.Host.Backups.Runs {
		if run.App != f.App || run.Block != f.Block || run.Request != request {
			continue
		}
		if run.Result != backupUploaded {
			return false, fmt.Errorf("the host's final backup %s of %s %s, so nothing was removed; the host retries it, and a later unsubscribe removes it once it uploads", request, f.Kept, run.Result)
		}
		if f.MaxAge == 0 {
			return true, nil
		}
		started, err := time.Parse(time.RFC3339, run.At)
		if err != nil {
			return false, fmt.Errorf("reading when the host started the final backup %s of %s, so nothing was removed: %w", request, f.Kept, err)
		}
		if f.Now.Sub(started) > f.MaxAge {
			return false, f.askAnew(ctx)
		}
		return true, nil
	}
	return false, handler.Wait("the host has not yet uploaded the final backup %s of %s, which is kept until it does", request, f.Kept)
}
