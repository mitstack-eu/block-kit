//go:build k3scluster

package k3stest_test

import (
	"fmt"
	"os"
	"os/exec"
	"testing"

	"github.com/mitstack-eu/block-kit/helpers/k3stest"
)

// pod is no Job, whose controller would retry a pod the cluster refuses.
const pod = `{"apiVersion": "v1", "kind": "Pod", "metadata": {"name": "greeting"}, "spec": {"restartPolicy": "Never", "containers": [
  {"name": "greeting", "image": "public.ecr.aws/docker/library/busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec", "command": ["echo", "hello from a pod"]}]}}`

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
			if said, err := cluster.TryKubectl("wait", "--for=jsonpath={.status.phase}=Succeeded", "pod/greeting", "--timeout=3m"); err != nil {
				state, _ := cluster.TryKubectl("describe", "pod/greeting")
				t.Fatalf("the pod did not finish: %v\n%s\nwhat the cluster says of the pod:\n%s", err, said, state)
			}

			if said := string(cluster.Kubectl(nil, "logs", "pod/greeting")); said != "hello from a pod\n" {
				t.Errorf("the pod's log is %q; want %q", said, "hello from a pod\n")
			}
		})
	}
}
