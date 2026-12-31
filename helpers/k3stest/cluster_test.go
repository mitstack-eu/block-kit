//go:build k3scluster

package k3stest_test

import (
	"fmt"
	"os"
	"os/exec"
	"testing"

	"github.com/mitstack-eu/block-kit/helpers/k3stest"
)

// pod runs a released tools image, which GitHub serves without the download limit a public registry puts on a shared CI
// machine. It is no Job, whose controller would retry a pod the cluster refuses.
const pod = `{"apiVersion": "v1", "kind": "Pod", "metadata": {"name": "age"}, "spec": {"restartPolicy": "Never", "containers": [
  {"name": "age", "image": "ghcr.io/mitstack-eu/block-kit-tools:v0.140.0@sha256:d47a368b8521b50061f5c39c03fc37f0a039345d66f645fdf9371f8904eeda2b", "command": ["/age/age", "--version"]}]}}`

func useEngineInAUserNamespace(t *testing.T) {
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	engine := fmt.Sprintf("k3stest-engine-%d", os.Getpid())
	t.Cleanup(func() {
		if out, err := exec.Command(docker, "rm", "-f", "-v", engine).CombinedOutput(); err != nil {
			t.Errorf("remove the engine %s: %v\n%s", engine, err, out)
		}
	})
	if out, err := exec.Command("bash", "../../scripts/engine-in-user-namespace.sh", engine).CombinedOutput(); err != nil {
		t.Fatalf("start the engine: %v\n%s", err, out)
	}
	putDocker(t, fmt.Sprintf(`exec '%s' exec -i %s docker -H unix:///engine.sock "$@"`, docker, engine))
}

func TestK3sCluster_RunsAPodToCompletion(t *testing.T) {
	for name, use := range map[string]func(*testing.T){
		"on an ordinary engine":                func(*testing.T) {},
		"on an engine inside a user namespace": useEngineInAUserNamespace,
	} {
		t.Run(name, func(t *testing.T) {
			use(t)
			cluster := k3stest.Start(t)

			cluster.Kubectl([]byte(pod), "apply", "-f", "-")
			if said, err := cluster.TryKubectl("wait", "--for=jsonpath={.status.phase}=Succeeded", "pod/age", "--timeout=3m"); err != nil {
				state, _ := cluster.TryKubectl("describe", "pod/age")
				t.Fatalf("the pod did not finish: %v\n%s\nwhat the cluster says of the pod:\n%s", err, said, state)
			}

			if said := string(cluster.Kubectl(nil, "logs", "pod/age")); said != "v1.3.2\n" {
				t.Errorf("the pod's log is %q; want %q", said, "v1.3.2\n")
			}
		})
	}
}
