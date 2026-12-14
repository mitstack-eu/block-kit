//go:build guardimage

// The guard's image runs as a user with no privilege and refuses to start without the settings that name its reach route.
package main_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func guardImage(t *testing.T) string {
	t.Helper()
	ref := os.Getenv("GUARD_IMAGE")
	if ref == "" {
		t.Fatal("GUARD_IMAGE names no image; set it to the local reference of the guard's image")
	}
	return ref
}

func TestGuardImage_RunsAsAnUnprivilegedUser(t *testing.T) {
	ref := guardImage(t)

	out, err := exec.Command("docker", "image", "inspect", "-f", "{{.Config.User}}", ref).CombinedOutput()

	if err != nil || strings.TrimSpace(string(out)) != "65532:65532" {
		t.Fatalf("docker image inspect %s answered %q, %v; want the user 65532:65532", ref, out, err)
	}
}

func TestGuardImage_RefusesToStartWithoutItsReachRoute(t *testing.T) {
	ref := guardImage(t)

	out, err := exec.Command("docker", "run", "--rm", "--network", "none", ref).CombinedOutput()

	if err == nil || !strings.Contains(string(out), "-origin") {
		t.Fatalf("docker run %s with no settings answered %q, %v; want a refusal naming -origin", ref, out, err)
	}
}
