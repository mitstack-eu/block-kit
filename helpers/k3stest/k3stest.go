// Package k3stest, an optional helper, runs a real one-node Kubernetes cluster in a container for a test, on an ordinary Docker engine and on one inside a user namespace.
package k3stest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const Image = "rancher/k3s:v1.34.1-k3s1@sha256:5e0707cfd1239b358ef73f3254bc3eadc027dd30cd5ec6ca41e29e47652a1b8c"

const (
	readyWithin = 3 * time.Minute
	upLine      = "k3s is up and running"
	logTail     = "40"
)

// startK3s empties the root of the container's private cgroup namespace before k3s starts, since a cgroup hands its controllers to its pods only while it holds no process, and k3s does not empty it inside a user namespace.
const startK3s = `mkdir -p /sys/fs/cgroup/init
for p in $(cat /sys/fs/cgroup/cgroup.procs); do echo $p > /sys/fs/cgroup/init/cgroup.procs; done
for c in $(cat /sys/fs/cgroup/cgroup.controllers); do echo "+$c" > /sys/fs/cgroup/cgroup.subtree_control; done
exec k3s "$@"`

// Cluster is a running k3s, whose container and only node are both called Name.
type Cluster struct {
	Name string
	t    testing.TB
}

// Start returns a cluster that is ready to take a pod, which goes with its volumes when the test ends, or fails the test with the cause and the last lines k3s logged.
func Start(t testing.TB) *Cluster {
	t.Helper()
	c := &Cluster{Name: "k3stest-" + strings.ToLower(rand.Text()), t: t}
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "rm", "-f", "-v", c.Name).CombinedOutput(); err != nil {
			t.Errorf("remove the k3s container %s: %v\n%s", c.Name, err, out)
		}
	})
	args := []string{"run", "-d", "--name", c.Name, "--hostname", c.Name, "--privileged", "--cgroupns=private",
		"--entrypoint", "sh", Image, "-c", startK3s, "sh",
		"server", "--disable=traefik,metrics-server", "--kubelet-arg=feature-gates=KubeletInUserNamespace=true",
		// The disk is the machine's own, and at its default limits the kubelet deletes images and finished containers and evicts pods.
		"--kubelet-arg=eviction-hard=imagefs.available<0%,nodefs.available<0%", "--kubelet-arg=image-gc-high-threshold=100",
	}
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("start the k3s container: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), readyWithin)
	defer cancel()
	if err := c.awaitReady(ctx); err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("not within %s: %w", readyWithin, err)
		}
		logs, _ := exec.Command("docker", "logs", "--tail", logTail, c.Name).CombinedOutput()
		t.Fatalf("the k3s cluster is not ready for a pod: %v\nthe last lines k3s logged:\n%s", err, logs)
	}
	return c
}

// awaitReady reads the log before it runs a command in the container, since a command that lands in the root cgroup while k3s sets its cgroups up leaves the pods with no controller.
func (c *Cluster) awaitReady(ctx context.Context) error {
	if err := awaitLog(ctx, c.Name, upLine); err != nil {
		return err
	}
	node := "node/" + c.Name
	// Kubernetes refuses every pod until the default service account exists.
	for _, want := range [][2]string{{"create", node}, {"condition=Ready", node}, {"create", "serviceaccount/default"}} {
		args := []string{"exec", c.Name, "kubectl", "wait", "--for=" + want[0], want[1], "--timeout=" + readyWithin.String()}
		if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("kubectl wait --for=%s %s: %w\n%s", want[0], want[1], err, out)
		}
	}
	return nil
}

func awaitLog(ctx context.Context, container, want string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	logs := exec.CommandContext(ctx, "docker", "logs", "--follow", container)
	out, err := logs.StdoutPipe()
	if err != nil {
		return err
	}
	logs.Stderr = logs.Stdout
	if err := logs.Start(); err != nil {
		return err
	}
	lines := bufio.NewReader(out)
	for {
		line, err := lines.ReadString('\n')
		if strings.Contains(line, want) {
			cancel()
			_ = logs.Wait()
			return nil
		}
		if err != nil {
			_ = logs.Wait()
			if ctx.Err() != nil {
				return fmt.Errorf("no log line held %q: %w", want, ctx.Err())
			}
			if err != io.EOF {
				return fmt.Errorf("read the log for %q: %w", want, err)
			}
			return fmt.Errorf("the container's log ended with no line that holds %q", want)
		}
	}
}

// Kubectl runs kubectl in the cluster with stdin on its input and returns its output, or fails the test with what kubectl said.
func (c *Cluster) Kubectl(stdin []byte, args ...string) []byte {
	c.t.Helper()
	cmd := exec.Command("docker", append([]string{"exec", "-i", c.Name, "kubectl"}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(stdin), &stdout, &stderr
	if err := cmd.Run(); err != nil {
		c.t.Fatalf("kubectl %s: %v\n%s%s", strings.Join(args, " "), err, &stderr, &stdout)
	}
	return stdout.Bytes()
}

// TryKubectl runs kubectl in the cluster and returns all it printed, for a call whose failure is an answer; a stopped container is an error too, so check the text for the refusal you expect.
func (c *Cluster) TryKubectl(args ...string) (string, error) {
	out, err := exec.Command("docker", append([]string{"exec", c.Name, "kubectl"}, args...)...).CombinedOutput()
	return string(out), err
}
