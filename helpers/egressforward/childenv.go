package egressforward

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/helpers/egressnames"
)

// ErrNoForwarder is ChildEnv's refusal of an environment that names a guard but no forwarder.
var ErrNoForwarder = errors.New(egressnames.GuardAddressSetting + " names an egress guard but HTTPS_PROXY names no forwarder, so a child process could reach nothing outside")

// proxyNames are every name a child's tools read their proxy from, since curl and the aws CLI read a lowercase name before the uppercase one.
var proxyNames = []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"}

// ChildEnv returns env for a child process while env names a guard: its HTTPS_PROXY under every proxy name, and no other proxy or bypass setting in any case, since Python reads a name ending in _proxy whatever its case.
func ChildEnv(env []string) ([]string, error) {
	if lastValue(env, egressnames.GuardAddressSetting) == "" {
		return env, nil
	}
	forwarder := lastValue(env, "HTTPS_PROXY")
	if forwarder == "" {
		return nil, ErrNoForwarder
	}
	child := slices.DeleteFunc(slices.Clone(env), func(setting string) bool {
		return namesAnyOf(setting, "https_proxy", "http_proxy", "no_proxy", "all_proxy")
	})
	for _, name := range proxyNames {
		child = append(child, name+"="+forwarder)
	}
	return child, nil
}

// pointProcessAt leaves proxy the only https proxy the process, and any child inheriting its environment, can take.
func pointProcessAt(proxy string) error {
	for _, setting := range os.Environ() {
		if !namesAnyOf(setting, "https_proxy", "no_proxy", "all_proxy") {
			continue
		}
		name, _, _ := strings.Cut(setting, "=")
		if err := os.Unsetenv(name); err != nil {
			return fmt.Errorf("clearing %s: %w", name, err)
		}
	}
	return errors.Join(os.Setenv("HTTPS_PROXY", proxy), os.Setenv("https_proxy", proxy))
}

func namesAnyOf(setting string, lowerNames ...string) bool {
	name, _, _ := strings.Cut(setting, "=")
	return slices.Contains(lowerNames, strings.ToLower(name))
}

// lastValue reads name as a child process would, since os/exec keeps the last of a repeated name.
func lastValue(env []string, name string) string {
	for _, setting := range slices.Backward(env) {
		if k, v, _ := strings.Cut(setting, "="); k == name {
			return v
		}
	}
	return ""
}
