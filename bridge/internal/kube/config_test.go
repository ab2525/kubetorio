package kube

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func TestLoadContextDefaultsModeToObserve(t *testing.T) {
	path := writeFile(t, t.TempDir(), "kubetorio.yaml", `
contexts:
  - name: kind-dev
    kubeconfig: /tmp/kind-kubeconfig
`)

	context, err := LoadContext(path)
	if err != nil {
		t.Fatalf("LoadContext: %v", err)
	}
	if context.Name != "kind-dev" {
		t.Fatalf("name = %q, want kind-dev", context.Name)
	}
	if context.Kubeconfig != "/tmp/kind-kubeconfig" {
		t.Fatalf("kubeconfig = %q", context.Kubeconfig)
	}
	if context.Mode != ModeObserve {
		t.Fatalf("mode = %q, want %q", context.Mode, ModeObserve)
	}
	if !context.ReadOnly() {
		t.Fatal("default observe context must be read-only")
	}
}

func TestLoadContextModes(t *testing.T) {
	for _, mode := range []Mode{ModeObserve, ModeDryRun, ModeOperate} {
		t.Run(string(mode), func(t *testing.T) {
			path := writeFile(t, t.TempDir(), "kubetorio.yaml", `
contexts:
  - name: kind-dev
    mode: `+string(mode)+`
`)
			context, err := LoadContext(path)
			if err != nil {
				t.Fatalf("LoadContext: %v", err)
			}
			if context.Mode != mode {
				t.Fatalf("mode = %q, want %q", context.Mode, mode)
			}
			if want := mode == ModeObserve; context.ReadOnly() != want {
				t.Fatalf("ReadOnly = %v, want %v", context.ReadOnly(), want)
			}
		})
	}
}

func TestLoadContextRejectsInvalidMode(t *testing.T) {
	path := writeFile(t, t.TempDir(), "kubetorio.yaml", `
contexts:
  - name: kind-dev
    mode: mutate
`)
	if _, err := LoadContext(path); err == nil || !strings.Contains(err.Error(), "invalid mode") {
		t.Fatalf("error = %v, want invalid mode", err)
	}
}

func TestLoadContextRequiresExactlyOneContext(t *testing.T) {
	for name, content := range map[string]string{
		"none": "",
		"two": `
contexts:
  - name: a
  - name: b
`,
	} {
		t.Run(name, func(t *testing.T) {
			path := writeFile(t, t.TempDir(), "kubetorio.yaml", content)
			if _, err := LoadContext(path); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestLoadContextIgnoresOtherSpecSections(t *testing.T) {
	path := writeFile(t, t.TempDir(), "kubetorio.yaml", `
factorio:
  pollInterval: 250ms
contexts:
  - name: kind-dev
    kubeconfig: /tmp/kubeconfig
    namespaces:
      allow: ["demo-*"]
      protect: ["kube-system"]
    destroy:
      kinds: [Pod]
identity:
  requireMapping: true
`)

	context, err := LoadContext(path)
	if err != nil {
		t.Fatalf("LoadContext: %v", err)
	}
	if context.Name != "kind-dev" {
		t.Fatalf("name = %q", context.Name)
	}
}

func TestExpandPath(t *testing.T) {
	t.Setenv("HOME", "/home/tester")
	for input, want := range map[string]string{
		"~":            "/home/tester",
		"~/cfg":        filepath.Join("/home/tester", "cfg"),
		"/etc/kube":    "/etc/kube",
		"relative/cfg": "relative/cfg",
	} {
		got, err := expandPath(input)
		if err != nil {
			t.Fatalf("expandPath(%q): %v", input, err)
		}
		if got != want {
			t.Fatalf("expandPath(%q) = %q, want %q", input, got, want)
		}
	}
}

const testKubeconfig = `apiVersion: v1
kind: Config
clusters:
  - name: test
    cluster:
      server: https://127.0.0.1:6443
contexts:
  - name: test
    context:
      cluster: test
      user: test
current-context: test
users:
  - name: test
    user:
      token: test-token
`

func TestRESTConfigLoadsKubeconfig(t *testing.T) {
	path := writeFile(t, t.TempDir(), "config", testKubeconfig)
	context := ContextConfig{Name: "kind-dev", Kubeconfig: path}

	config, err := context.RESTConfig()
	if err != nil {
		t.Fatalf("RESTConfig: %v", err)
	}
	if config.Host != "https://127.0.0.1:6443" {
		t.Fatalf("host = %q", config.Host)
	}
	if config.BearerToken != "test-token" {
		t.Fatalf("token = %q", config.BearerToken)
	}
}

func TestRESTConfigUsesKubeconfigEnv(t *testing.T) {
	path := writeFile(t, t.TempDir(), "config", testKubeconfig)
	t.Setenv("KUBECONFIG", path)

	config, err := (ContextConfig{}).RESTConfig()
	if err != nil {
		t.Fatalf("RESTConfig: %v", err)
	}
	if config.Host != "https://127.0.0.1:6443" {
		t.Fatalf("host = %q", config.Host)
	}
}
