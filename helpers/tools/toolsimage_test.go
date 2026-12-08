//go:build toolsimage

package tools_test

// The tools image TOOLS_IMAGE names holds every file at its pin with each tool in a layer of its own that it copies into a directory it names, and copy-tool.sh copies each out of a published one through Docker and over the registry's HTTP API, where it reads that one layer, and the image runs its sign-in companion, which keeps its key on a fresh volume, its probe and its certificate program.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/tools"
	"github.com/mitstack-eu/block-kit/helpers/tools/toolstest"
)

func everyFile() []tools.File {
	return append([]tools.File{tools.Age, tools.AgeKeygen, tools.NSAFramework, tools.NSAConfigInputs, tools.K3sInstaller, tools.SignInCA, tools.Probe, tools.Cert,
		{Path: tools.CopyScriptPath, SHA256: sha(tools.CopyScript)}}, tools.KubeBenchConfig...)
}

func toolOf(f tools.File) string { return strings.Split(f.Path, "/")[1] }

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestToolsImage_HoldsEveryFileAtItsPinInALayerOfItsOwn(t *testing.T) {
	image := os.Getenv("TOOLS_IMAGE")
	id := docker(t, "create", image, "/none")
	t.Cleanup(func() { _ = exec.Command("docker", "rm", id).Run() })
	held := map[string]bool{}

	for _, f := range everyFile() {
		dest := filepath.Join(t.TempDir(), "file")
		docker(t, "cp", id+":"+f.Path, dest)
		raw, err := os.ReadFile(dest)
		if sum := sha256.Sum256(raw); err != nil || hex.EncodeToString(sum[:]) != f.SHA256 {
			t.Errorf("%s in %s has sha256 %x (%v); want the pin %s", f.Path, image, sum, err, f.SHA256)
		}
		held[toolOf(f)] = true
	}
	held[toolOf(tools.File{Path: tools.SignInPath})] = true
	held["data"] = true

	if layers := docker(t, "image", "inspect", "-f", "{{len .RootFS.Layers}}", image); layers != strconv.Itoa(len(held)) {
		t.Errorf("%s has %s layers; want %d, one for each tool and one for the companion's data folder", image, layers, len(held))
	}
}

func TestToolsImage_CopiesEveryLayerIntoADirectoryItNames(t *testing.T) {
	image := os.Getenv("TOOLS_IMAGE")
	// docker image history reads only a local image, and docker create pulls a published one.
	id := docker(t, "create", image, "/none")
	t.Cleanup(func() { _ = exec.Command("docker", "rm", id).Run() })
	for _, step := range strings.Split(docker(t, "image", "history", "--no-trunc", "--format", "{{.CreatedBy}}", image), "\n") {
		words := strings.Fields(strings.ReplaceAll(step, "# buildkit", ""))
		if len(words) > 1 && (words[0] == "COPY" || words[0] == "ADD") && strings.Trim(words[len(words)-1], "./") == "" {
			t.Errorf("%s has the layer %q copied into the root; copy-tool.sh reads first the layer whose instruction names a file's directory, and the root names every one", image, step)
		}
	}
}

func TestToolsImage_CopyToolCopiesEveryFileThroughDockerAndOverTheRegistryAPI(t *testing.T) {
	image := os.Getenv("TOOLS_IMAGE")
	if !regexp.MustCompile(`@sha256:[0-9a-f]{64}$`).MatchString(image) {
		t.Fatalf("TOOLS_IMAGE = %q; want a published image named by digest", image)
	}
	overAPI := toolstest.Setting + "=https://" + strings.SplitN(image, "/", 2)[0]
	layerOf, read := map[string]string{}, regexp.MustCompile(`reading layer (sha256:[0-9a-f]{64})`)

	for _, f := range everyFile() {
		f.Image = image
		_, viaDocker := runScript(t, nil, f.Args(filepath.Join(t.TempDir(), "docker"))...)
		out, viaAPI := runScript(t, []string{overAPI}, f.Args(filepath.Join(t.TempDir(), "api"))...)
		layers := read.FindAllStringSubmatch(out, -1)
		if viaDocker != 0 || viaAPI != 0 || len(layers) != 1 {
			t.Fatalf("copying %s exits %d through Docker and %d over the API, reading %d layers; want 0, 0 and one\n%s", f.Path, viaDocker, viaAPI, len(layers), out)
		}
		if seen := layerOf[toolOf(f)]; seen != "" && seen != layers[0][1] {
			t.Errorf("%s comes from layer %s, and its tool's other files from %s", f.Path, layers[0][1], seen)
		}
		layerOf[toolOf(f)] = layers[0][1]
	}

	distinct := map[string]bool{}
	for _, layer := range layerOf {
		distinct[layer] = true
	}
	if len(distinct) != len(layerOf) {
		t.Errorf("tools share layers: %v; want each tool in a layer of its own", layerOf)
	}
}

func TestToolsImage_RunsTheSignInCompanion(t *testing.T) {
	image := os.Getenv("TOOLS_IMAGE")

	out := docker(t, "run", "--rm", "--network", "none", "--entrypoint", tools.SignInPath, image, "-version")

	if !strings.HasPrefix(out, "mitstack-signin ") {
		t.Errorf("%s -version in %s printed %q; want it to name itself", tools.SignInPath, image, out)
	}
}

func TestToolsImage_SignInCompanionKeepsItsKeyOnAFreshVolumeWithEveryCapabilityDropped(t *testing.T) {
	image := os.Getenv("TOOLS_IMAGE")
	volume := docker(t, "volume", "create")
	t.Cleanup(func() { docker(t, "volume", "rm", volume) })
	id := docker(t, "run", "-d", "--cap-drop", "ALL", "--network", "none", "-v", volume+":/data", "--entrypoint", tools.SignInPath, image)
	t.Cleanup(func() { docker(t, "rm", "-f", id) })

	// The companion logs that it serves only after it has written its key, and exits when it cannot, which ends its log.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	logs, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	follow := exec.CommandContext(ctx, "docker", "logs", "-f", id)
	follow.Stdout, follow.Stderr = out, out
	if err := follow.Start(); err != nil {
		t.Fatalf("docker logs -f %s: %v", id, err)
	}
	out.Close()
	var seen []string
	serving := false
	for lines := bufio.NewScanner(logs); !serving && lines.Scan(); {
		seen = append(seen, lines.Text())
		serving = strings.Contains(lines.Text(), "mitstack-signin serves ")
	}
	cancel()
	logs.Close()
	_ = follow.Wait()

	if !serving {
		t.Fatalf("the companion in %s never served on a fresh volume with every capability dropped; its log:\n%s", image, strings.Join(seen, "\n"))
	}
	docker(t, "cp", id+":/data/key", filepath.Join(t.TempDir(), "key"))
	if state := docker(t, "inspect", "-f", "{{.State.Running}}", id); state != "true" {
		logs, _ := exec.Command("docker", "logs", id).CombinedOutput()
		t.Errorf("the companion in %s stopped after writing its key; running = %s\nits log:\n%s", image, state, logs)
	}
}

func TestToolsImage_RunsTheProbe(t *testing.T) {
	image := os.Getenv("TOOLS_IMAGE")
	if runtime.GOOS+"/"+runtime.GOARCH != "linux/amd64" {
		t.Fatalf("the probe copied out of %s is a linux/amd64 program, so this test runs on linux/amd64, not %s/%s", image, runtime.GOOS, runtime.GOARCH)
	}
	app := httptest.NewServer(http.RedirectHandler("http://127.0.0.1:9/", http.StatusFound))
	t.Cleanup(app.Close)
	copied, id := filepath.Join(t.TempDir(), "mitstack-probe"), docker(t, "create", "--entrypoint", tools.ProbePath, image)
	t.Cleanup(func() { docker(t, "rm", id) })
	docker(t, "cp", id+":"+tools.ProbePath, copied)

	refused, err := exec.Command("docker", "run", "--rm", "--network", "none", "--entrypoint", tools.ProbePath, image, "http://127.0.0.1:9/").CombinedOutput()
	redirected, redirectErr := exec.Command(copied, app.URL+"/").CombinedOutput()

	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(refused), "connection refused") {
		t.Errorf("%s in %s exited %v, printing %q; want 1 and the refused connection named", tools.ProbePath, image, err, refused)
	}
	if redirectErr != nil || !strings.Contains(string(redirected), "302 Found") {
		t.Errorf("%s copied out of %s exited %v on a 302, printing %q; want 0 and the answer named", tools.ProbePath, image, redirectErr, redirected)
	}
}

func TestToolsImage_RunsTheCertProgram(t *testing.T) {
	image := os.Getenv("TOOLS_IMAGE")
	if runtime.GOOS+"/"+runtime.GOARCH != "linux/amd64" {
		t.Fatalf("the program copied out of %s is a linux/amd64 program, so this test runs on linux/amd64, not %s/%s", image, runtime.GOOS, runtime.GOARCH)
	}
	copied, id := filepath.Join(t.TempDir(), "mitstack-cert"), docker(t, "create", "--entrypoint", tools.CertPath, image)
	t.Cleanup(func() { docker(t, "rm", id) })
	docker(t, "cp", id+":"+tools.CertPath, copied)
	authority, app := filepath.Join(t.TempDir(), "authority"), filepath.Join(t.TempDir(), "shop")

	var days []byte
	for _, args := range [][]string{{"authority", authority}, {"issue", authority, "shop-web", app}, {"days-left", authority, app}} {
		out, err := exec.Command(copied, args...).Output()
		if err != nil {
			t.Fatalf("%s %s copied out of %s: %v", tools.CertPath, strings.Join(args, " "), image, err)
		}
		days = out
	}

	if left, err := strconv.Atoi(strings.TrimSpace(string(days))); err != nil || left < 89 || left > 90 {
		t.Errorf("days-left of a certificate just issued printed %q on stdout; want 89 or 90 alone", days)
	}
}
