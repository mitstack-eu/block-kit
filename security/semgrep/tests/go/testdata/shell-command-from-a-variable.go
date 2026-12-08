//go:build ignore

package fixtures

import (
	"context"
	"os/exec"
)

func run(ctx context.Context, script, file string) {
	// ruleid: go-shell-command-from-a-variable
	exec.Command("sh", "-c", script)
	// ruleid: go-shell-command-from-a-variable
	exec.CommandContext(ctx, "bash", "-c", "tar -xf "+file)
	// ok: go-shell-command-from-a-variable
	exec.Command("tar", "-xf", file)
	// ok: go-shell-command-from-a-variable
	exec.Command("sh", "-c", "echo ready")
}
