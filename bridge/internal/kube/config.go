// Package kube loads one Kubetorio context's Kubernetes configuration and
// runs the shared informer set for the core workload kinds (spec 8.2, 8.4).
package kube

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Mode is the per-context safety mode from spec 8.4 and 9.
type Mode string

const (
	ModeObserve Mode = "observe"
	ModeDryRun  Mode = "dryrun"
	ModeOperate Mode = "operate"
)

// Valid reports whether m is one of the spec modes. The empty mode is valid
// because it defaults to observe.
func (m Mode) Valid() bool {
	switch m {
	case "", ModeObserve, ModeDryRun, ModeOperate:
		return true
	default:
		return false
	}
}

// ContextConfig is one entry from the spec 8.4 contexts list.
type ContextConfig struct {
	Name       string `yaml:"name"`
	Kubeconfig string `yaml:"kubeconfig"`
	Mode       Mode   `yaml:"mode"`
}

// EffectiveMode returns the configured mode, defaulting to observe.
func (c ContextConfig) EffectiveMode() Mode {
	if c.Mode == "" {
		return ModeObserve
	}
	return c.Mode
}

// ReadOnly reports whether the bridge's own credentials must be read-only.
// Spec 9: observe is the read-only mode; dryrun and operate need mutating
// calls (with server-side dry run for dryrun).
func (c ContextConfig) ReadOnly() bool {
	return c.EffectiveMode() == ModeObserve
}

// Validate checks the fields this package consumes. Other spec 8.4 fields
// (namespaces, destroy, secrets, ...) belong to later milestones.
func (c ContextConfig) Validate() error {
	if !c.Mode.Valid() {
		return fmt.Errorf("kube: context %q: invalid mode %q (want observe, dryrun or operate)", c.Name, c.Mode)
	}
	return nil
}

// Config is the spec 8.4 config file shape. Only Contexts is consumed here;
// the remaining sections are decoded and ignored so a complete config file
// stays valid as later milestones add their fields.
type Config struct {
	Contexts []ContextConfig `yaml:"contexts"`
}

// LoadContext reads path and returns its single context. M2 supports one
// context; a missing mode defaults to observe. M4 extends this to multiple
// contexts.
func LoadContext(path string) (ContextConfig, error) {
	file, err := os.Open(path)
	if err != nil {
		return ContextConfig{}, fmt.Errorf("kube: open config %s: %w", path, err)
	}
	defer file.Close()

	var config Config
	if err := yaml.NewDecoder(file).Decode(&config); err != nil && err != io.EOF {
		return ContextConfig{}, fmt.Errorf("kube: decode config %s: %w", path, err)
	}
	if len(config.Contexts) == 0 {
		return ContextConfig{}, fmt.Errorf("kube: config %s: no contexts configured", path)
	}
	if len(config.Contexts) > 1 {
		return ContextConfig{}, fmt.Errorf("kube: config %s: %d contexts configured; M2 supports one", path, len(config.Contexts))
	}

	context := config.Contexts[0]
	context.Mode = context.EffectiveMode()
	if err := context.Validate(); err != nil {
		return ContextConfig{}, fmt.Errorf("kube: config %s: %w", path, err)
	}
	return context, nil
}

// RESTConfig loads the context's kubeconfig. An empty kubeconfig uses the
// standard client-go loading rules (KUBECONFIG, then ~/.kube/config).
func (c ContextConfig) RESTConfig() (*rest.Config, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if c.Kubeconfig != "" {
		path, err := expandPath(c.Kubeconfig)
		if err != nil {
			return nil, err
		}
		rules.ExplicitPath = path
	}

	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{}).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kube: context %q: load kubeconfig: %w", c.Name, err)
	}
	config.UserAgent = "kubetorio-bridge"
	return config, nil
}

// NewClient builds the Kubernetes client for this context. Observe mode gets
// a transport that refuses every non-GET request, so the bridge cannot issue
// anything beyond get/list/watch even if its credentials allow more.
func (c ContextConfig) NewClient() (kubernetes.Interface, error) {
	config, err := c.RESTConfig()
	if err != nil {
		return nil, err
	}
	if c.ReadOnly() {
		config = ReadOnlyConfig(config)
	}
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("kube: context %q: create client: %w", c.Name, err)
	}
	return client, nil
}

func expandPath(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("kube: expand %s: %w", path, err)
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}
