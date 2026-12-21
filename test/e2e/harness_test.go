package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/rcon"
)

const (
	kubeContext   = "kind-e2e"
	namespaceName = "kubetorio-e2e"
	rconPassword  = "kubetorio"
	kindNodeImage = "kindest/node:v1.31.0"

	// Scenario images are rebuilt as local single-platform tags and loaded
	// into kind. Loading Docker Hub's multi-platform manifest directly fails
	// with newer kind/containerd combinations ("content digest ... not found").
	busyboxImage136 = "kubetorio-e2e-busybox:1.36"
	busyboxImage137 = "kubetorio-e2e-busybox:1.37"

	startupTimeout = 180 * time.Second
	worldTimeout   = 120 * time.Second
	pollInterval   = 100 * time.Millisecond
)

type stack struct {
	t       *testing.T
	parentT *testing.T
	root    string
	dataDir string

	cluster       string
	project       string
	kubeconfig    string
	internalKube  string
	modZip        string
	modVersion    string
	bridgeBinary  string
	factorioImage string
	kindNodeImage string
	rconAddr      string

	composeEnv []string
	rcon       *rcon.Client
}

func newStack(t *testing.T) *stack {
	t.Helper()
	root := repositoryRoot(t)
	dataDir := t.TempDir()

	modVersion := readModVersion(t, root)
	modZip := firstEnv("KUBETORIO_MOD_ZIP", filepath.Join(root, "dist", "kubetorio_"+modVersion+".zip"))
	if !filepath.IsAbs(modZip) {
		modZip = filepath.Join(root, modZip)
	}
	requireFile(t, modZip, "run make mod-zip")

	factorioImage := firstEnv("KUBETORIO_FACTORIO_IMAGE", "kubetorio-factorio:dev")
	bridgeBinary := firstEnv("KUBETORIO_E2E_BRIDGE_BINARY", filepath.Join(root, "dist", "kubetorio-linux-amd64"))
	if !filepath.IsAbs(bridgeBinary) {
		bridgeBinary = filepath.Join(root, bridgeBinary)
	}
	requireFile(t, bridgeBinary, "run make e2e-live")
	requireCommand(t, "docker")
	requireCommand(t, "kind")
	requireCommand(t, "kubectl")

	port := freePort(t)
	s := &stack{
		t:             t,
		parentT:       t,
		root:          root,
		dataDir:       dataDir,
		cluster:       fmt.Sprintf("kubetorio-e2e-%d", os.Getpid()),
		project:       fmt.Sprintf("kubetorio-e2e-%d", os.Getpid()),
		kubeconfig:    filepath.Join(dataDir, "kubeconfig"),
		internalKube:  filepath.Join(dataDir, "config", "kubeconfig"),
		modZip:        modZip,
		modVersion:    modVersion,
		bridgeBinary:  bridgeBinary,
		factorioImage: factorioImage,
		kindNodeImage: firstEnv("KUBETORIO_KIND_NODE_IMAGE", kindNodeImage),
		rconAddr:      net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
	}
	s.composeEnv = append(os.Environ(),
		"KUBETORIO_E2E_DATA="+s.dataDir,
		"KUBETORIO_E2E_RCON_PORT="+strconv.Itoa(port),
		"KUBETORIO_E2E_KIND_NETWORK=kind",
		"KUBETORIO_E2E_BRIDGE_BINARY="+s.bridgeBinary,
		"KUBETORIO_FACTORIO_IMAGE="+s.factorioImage,
		"KUBETORIO_MOD_ZIP="+s.modZip,
		"KUBETORIO_MOD_VERSION="+s.modVersion,
		"KUBETORIO_RCON_PASSWORD="+rconPassword,
		"GAME_PASSWORD=kubetorio",
	)
	return s
}

func (s *stack) up(ctx context.Context) {
	s.t.Helper()

	if output, err := s.command(nil, "docker", "image", "inspect", s.factorioImage).CombinedOutput(); err != nil {
		s.t.Fatalf("Factorio image %s is missing (run make image): %v\n%s", s.factorioImage, err, output)
	}

	// Remove a leftover cluster from a previous interrupted run with the same
	// process id before creating the fresh one.
	_ = s.command(nil, "kind", "delete", "cluster", "--name", s.cluster).Run()
	step := time.Now()
	s.t.Logf("creating kind cluster %s with %s", s.cluster, s.kindNodeImage)
	// A fixed Docker network name lets the compose stack join kind's network
	// so the bridge can reach the API server without host port forwarding.
	kindEnv := []string{"KIND_EXPERIMENTAL_DOCKER_NETWORK=kind"}
	output, err := s.command(kindEnv, "kind", "create", "cluster",
		"--name", s.cluster,
		"--config", filepath.Join(s.root, "test", "e2e", "kind.yaml"),
		"--image", s.kindNodeImage,
		"--wait", "180s").CombinedOutput()
	if err != nil {
		s.t.Fatalf("kind create cluster: %v\n%s", err, output)
	}

	s.t.Logf("kind cluster ready in %s", time.Since(step).Round(time.Second))
	step = time.Now()
	hostConfig, err := s.command(nil, "kind", "get", "kubeconfig", "--name", s.cluster).Output()
	if err != nil {
		s.t.Fatalf("kind get kubeconfig: %v", err)
	}
	if err := os.WriteFile(s.kubeconfig, hostConfig, 0o600); err != nil {
		s.t.Fatalf("write host kubeconfig: %v", err)
	}

	internalConfig, err := s.command(nil, "kind", "get", "kubeconfig", "--name", s.cluster, "--internal").Output()
	if err != nil {
		s.t.Fatalf("kind get internal kubeconfig: %v", err)
	}
	// The internal kubeconfig points at the control-plane container IP on the
	// shared kind network. Certificate verification is relaxed for this
	// throwaway cluster; the credentials stay inside the temp directory.
	if err := os.MkdirAll(filepath.Dir(s.internalKube), 0o700); err != nil {
		s.t.Fatalf("create config dir: %v", err)
	}
	if err := os.WriteFile(s.internalKube, internalConfig, 0o600); err != nil {
		s.t.Fatalf("write internal kubeconfig: %v", err)
	}
	if output, err := s.command(nil, "kubectl", "--kubeconfig", s.internalKube, "config", "set-cluster",
		"kind-"+s.cluster, "--insecure-skip-tls-verify=true").CombinedOutput(); err != nil {
		s.t.Fatalf("relax internal kubeconfig TLS: %v\n%s", err, output)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(s.internalKube), "config.yaml"),
		[]byte(fmt.Sprintf("contexts:\n  - name: %s\n    kubeconfig: /etc/kubetorio/kubeconfig\n    mode: observe\n", kubeContext)), 0o600); err != nil {
		s.t.Fatalf("write bridge config: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(s.dataDir, "saves"), 0o700); err != nil {
		s.t.Fatalf("create saves dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(s.dataDir, "layout"), 0o700); err != nil {
		s.t.Fatalf("create layout dir: %v", err)
	}

	s.t.Logf("waiting for kind nodes")
	if output, err := s.kubectl("wait", "--for=condition=Ready", "nodes", "--all", "--timeout=180s").CombinedOutput(); err != nil {
		s.t.Fatalf("kubectl wait nodes: %v\n%s", err, output)
	}
	s.t.Logf("kind nodes ready in %s", time.Since(step).Round(time.Second))
	step = time.Now()

	// Preload scenario images so a rolling update never depends on a registry
	// pull from inside the kind nodes.
	for _, image := range []struct{ source, target string }{
		{"busybox:1.36", busyboxImage136},
		{"busybox:1.37", busyboxImage137},
	} {
		s.buildLocalImage(image.source, image.target)
		if output, err := s.command(nil, "kind", "load", "docker-image", "--name", s.cluster, image.target).CombinedOutput(); err != nil {
			s.t.Fatalf("kind load %s: %v\n%s", image.target, err, output)
		}
	}
	s.t.Logf("scenario images loaded in %s", time.Since(step).Round(time.Second))
	step = time.Now()

	s.t.Logf("starting compose stack %s", s.project)
	if output, err := s.compose("up", "-d").CombinedOutput(); err != nil {
		s.t.Fatalf("docker compose up: %v\n%s", err, output)
	}
	s.t.Logf("compose up in %s", time.Since(step).Round(time.Second))
	step = time.Now()

	s.dial(ctx)
	s.t.Logf("RCON ready in %s", time.Since(step).Round(time.Second))
	step = time.Now()
	s.waitForSurface(ctx)
	s.t.Logf("initial world rendered in %s", time.Since(step).Round(time.Second))
}

func (s *stack) down() {
	t := s.parentT
	if os.Getenv("KUBETORIO_E2E_KEEP") != "" {
		t.Logf("KUBETORIO_E2E_KEEP set; leaving kind cluster %s and compose project %s running", s.cluster, s.project)
		return
	}
	if t.Failed() {
		t.Logf("compose logs at failure:\n%s", s.composeLogs())
		if output, err := s.compose("ps", "-a").CombinedOutput(); err == nil {
			t.Logf("compose ps:\n%s", output)
		}
	}
	if s.rcon != nil {
		_ = s.rcon.Close()
		s.rcon = nil
	}
	output, err := s.compose("down", "-v", "--remove-orphans").CombinedOutput()
	if err != nil {
		t.Logf("docker compose down: %v\n%s", err, output)
	}
	if output, err := s.command(nil, "kind", "delete", "cluster", "--name", s.cluster).CombinedOutput(); err != nil {
		t.Logf("kind delete cluster: %v\n%s", err, output)
		// OrbStack occasionally fails to deliver the container exit event.
		// Remove the node containers directly and retry once.
		for _, node := range []string{s.cluster + "-control-plane", s.cluster + "-worker"} {
			_ = s.command(nil, "docker", "rm", "-f", node).Run()
		}
		if retry, retryErr := s.command(nil, "kind", "delete", "cluster", "--name", s.cluster).CombinedOutput(); retryErr != nil {
			t.Logf("kind delete cluster retry: %v\n%s", retryErr, retry)
		}
	}
}

func (s *stack) buildLocalImage(source, target string) {
	s.t.Helper()
	cmd := s.command(nil, "docker", "build", "-q", "-t", target, "-")
	cmd.Stdin = strings.NewReader("FROM " + source + "\n")
	if output, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("docker build %s from %s: %v\n%s", target, source, err, output)
	}
}

func (s *stack) compose(args ...string) *exec.Cmd {
	base := []string{"compose", "--project-name", s.project,
		"-f", filepath.Join(s.root, "test", "e2e", "compose.yaml")}
	cmd := s.command(s.composeEnv, "docker", append(base, args...)...)
	cmd.Dir = s.root
	return cmd
}

func (s *stack) kubectl(args ...string) *exec.Cmd {
	base := []string{"--kubeconfig", s.kubeconfig}
	return s.command(nil, "kubectl", append(base, args...)...)
}

func (s *stack) kubectlApply(path string) {
	s.t.Helper()
	output, err := s.kubectl("apply", "-f", path).CombinedOutput()
	if err != nil {
		s.t.Fatalf("kubectl apply %s: %v\n%s", path, err, output)
	}
}

func (s *stack) command(extraEnv []string, name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), extraEnv...)
	return cmd
}

func (s *stack) dial(ctx context.Context) {
	s.t.Helper()
	if s.rcon != nil {
		_ = s.rcon.Close()
		s.rcon = nil
	}
	dialCtx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()

	dialer := rcon.Dialer{
		Addr:          s.rconAddr,
		Password:      rconPassword,
		Options:       rcon.Options{Timeout: 5 * time.Second, MaxPacketLen: rcon.DefaultMaxPacketLen},
		RetryInterval: 250 * time.Millisecond,
	}
	client, err := dialer.Dial(dialCtx)
	if err != nil {
		s.t.Fatalf("dial RCON: %v\ncompose logs:\n%s", err, s.composeLogs())
	}

	last := ""
	for {
		raw, err := client.Execute("/kt-hello")
		if err == nil {
			if _, parseErr := protocol.ParseHello(raw); parseErr == nil {
				break
			} else {
				last = parseErr.Error()
			}
		} else {
			last = err.Error()
		}
		select {
		case <-dialCtx.Done():
			_ = client.Close()
			s.t.Fatalf("wait for /kt-hello: %v (last: %s)\ncompose logs:\n%s", dialCtx.Err(), last, s.composeLogs())
		case <-time.After(250 * time.Millisecond):
		}
	}
	s.rcon = client
}

func (s *stack) waitForSurface(ctx context.Context) {
	s.t.Helper()
	s.waitFor(ctx, startupTimeout, func() (bool, error) {
		snapshot, err := s.dump()
		if err != nil {
			return false, err
		}
		if snapshot.Surface == nil || !snapshot.Surface.Exists {
			return false, nil
		}
		return len(nodesIn(snapshot)) >= 1, nil
	})
}

func (s *stack) dump() (oracle.Snapshot, error) {
	if s.rcon == nil {
		return oracle.Snapshot{}, fmt.Errorf("RCON is not connected")
	}
	var pages []oracle.Dump
	cursor := ""
	for page := 0; page < 10000; page++ {
		command := "/kt-dump " + kubeContext
		if cursor != "" {
			command += " " + cursor
		}
		raw, err := s.rcon.Execute(command)
		if err != nil {
			return oracle.Snapshot{}, err
		}
		dump, err := oracle.Parse(raw)
		if err != nil {
			return oracle.Snapshot{}, err
		}
		pages = append(pages, dump)
		if dump.Done {
			return oracle.Merge(pages)
		}
		if dump.NextCursor == nil {
			return oracle.Snapshot{}, fmt.Errorf("page %d has no next cursor", dump.Cursor)
		}
		cursor = strconv.Itoa(*dump.NextCursor)
	}
	return oracle.Snapshot{}, fmt.Errorf("dump exceeded 10000 pages")
}

func (s *stack) waitFor(ctx context.Context, timeout time.Duration, condition func() (bool, error)) time.Duration {
	s.t.Helper()
	start := time.Now()
	deadline := start.Add(timeout)
	var lastErr error
	for {
		ok, err := condition()
		if err == nil && ok {
			return time.Since(start)
		}
		lastErr = err
		if time.Now().After(deadline) {
			if lastErr != nil {
				s.t.Fatalf("condition not met within %s: %v", timeout, lastErr)
			}
			s.t.Fatalf("condition not met within %s", timeout)
		}
		select {
		case <-ctx.Done():
			s.t.Fatalf("context ended while waiting: %v", ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}

func (s *stack) resetWorkload(ctx context.Context, replicas int) {
	s.t.Helper()
	output, err := s.kubectl("get", "namespace", namespaceName, "-o", "name", "--ignore-not-found").CombinedOutput()
	if err != nil {
		s.t.Fatalf("kubectl get namespace: %v\n%s", err, output)
	}
	if strings.TrimSpace(string(output)) != "" {
		output, err := s.kubectl("delete", "namespace", namespaceName, "--wait=true", "--timeout=120s").CombinedOutput()
		if err != nil {
			s.t.Fatalf("kubectl delete namespace: %v\n%s", err, output)
		}
	}
	lastLog := time.Now()
	s.waitFor(ctx, worldTimeout, func() (bool, error) {
		snapshot, err := s.dump()
		if err != nil {
			return false, err
		}
		pods := podsInNamespace(snapshot, namespaceName)
		if time.Since(lastLog) >= 15*time.Second {
			s.t.Logf("waiting for namespace %s to leave the world: %d pods: %s", namespaceName, len(pods), describePods(pods))
			if output, err := s.kubectl("get", "pods", "-A", "-o", "wide").CombinedOutput(); err == nil {
				s.t.Logf("kubernetes pods:\n%s", output)
			}
			lastLog = time.Now()
		}
		return len(pods) == 0, nil
	})

	s.kubectlApply(filepath.Join(s.root, "test", "e2e", "manifests", "namespace.yaml"))
	s.kubectlApply(filepath.Join(s.root, "test", "e2e", "manifests", "web.yaml"))
	if replicas != 2 {
		output, err := s.kubectl("-n", namespaceName, "scale", "deployment/web", "--replicas", strconv.Itoa(replicas)).CombinedOutput()
		if err != nil {
			s.t.Fatalf("kubectl scale: %v\n%s", err, output)
		}
	}
}

// waitForAPIPodCount waits until the Kubernetes API reports count pods in the
// scenario namespace and returns when the test observed that state. It lets
// the scale scenario separate informer/bridge latency from the time the
// ReplicaSet controller needs to create pods.
func (s *stack) waitForAPIPodCount(ctx context.Context, count int, timeout time.Duration) time.Time {
	s.t.Helper()
	var observed time.Time
	s.waitFor(ctx, timeout, func() (bool, error) {
		output, err := s.kubectl("-n", namespaceName, "get", "pods", "-o", "json").Output()
		if err != nil {
			return false, err
		}
		var list struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(output, &list); err != nil {
			return false, err
		}
		if len(list.Items) != count {
			return false, nil
		}
		observed = time.Now()
		return true, nil
	})
	return observed
}

func (s *stack) waitForPods(ctx context.Context, count int, timeout time.Duration) {
	s.t.Helper()
	s.waitFor(ctx, timeout, func() (bool, error) {
		snapshot, err := s.dump()
		if err != nil {
			return false, err
		}
		return len(podsInNamespace(snapshot, namespaceName)) == count, nil
	})
}

func (s *stack) waitForRollout(ctx context.Context) {
	s.t.Helper()
	output, err := s.kubectl("-n", namespaceName, "rollout", "status", "deployment/web", "--timeout=180s").CombinedOutput()
	if err != nil {
		s.t.Fatalf("kubectl rollout status: %v\n%s", err, output)
	}
}

func (s *stack) waitForStableWorld(ctx context.Context) {
	s.t.Helper()
	// Wait for the informer set to render every pod the API currently lists,
	// then require the complete layout signature to stay unchanged briefly.
	var last string
	stable := 0
	lastLog := time.Now()
	s.waitFor(ctx, worldTimeout, func() (bool, error) {
		snapshot, err := s.dump()
		if err != nil {
			return false, err
		}
		expected, err := s.clusterPodUIDs()
		if err != nil {
			return false, err
		}
		actual := make(map[string]bool)
		for _, entity := range snapshot.Entities {
			if entity.Tags["role"] == "pod" {
				actual[strings.TrimPrefix(entity.Key, "pod/")] = true
			}
		}
		missing, extra := diffKeys(expected, actual)
		complete := len(missing) == 0 && len(extra) == 0
		if time.Since(lastLog) >= 15*time.Second {
			s.t.Logf("waiting for stable world: pods api=%d rendered=%d missing=%v extra=%v", len(expected), len(actual), missing, extra)
			lastLog = time.Now()
		}
		if snapshot.Surface == nil || !snapshot.Surface.Exists || !complete {
			stable = 0
			return false, nil
		}
		signature := signatureOf(snapshot)
		if signature == last {
			stable++
		} else {
			stable = 0
			last = signature
		}
		return stable >= 5, nil
	})
}

func (s *stack) clusterPodUIDs() (map[string]bool, error) {
	output, err := s.kubectl("get", "pods", "-A", "-o", "json").Output()
	if err != nil {
		return nil, err
	}
	var list struct {
		Items []struct {
			Metadata struct {
				UID string `json:"uid"`
			} `json:"metadata"`
		} `json:"items"`
	}
	if err := json.Unmarshal(output, &list); err != nil {
		return nil, err
	}
	uids := make(map[string]bool, len(list.Items))
	for _, item := range list.Items {
		uids[item.Metadata.UID] = true
	}
	return uids, nil
}

func diffKeys(want, got map[string]bool) (missing, extra []string) {
	for key := range want {
		if !got[key] {
			missing = append(missing, key)
		}
	}
	for key := range got {
		if !want[key] {
			extra = append(extra, key)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	return missing, extra
}

func (s *stack) restartBridge(ctx context.Context) {
	s.t.Helper()
	output, err := s.compose("restart", "bridge").CombinedOutput()
	if err != nil {
		s.t.Fatalf("restart bridge: %v\n%s", err, output)
	}
}

// restartFactorio stops both services, optionally deletes the Factorio save
// and/or the bridge layout store, then starts them again.
func (s *stack) restartFactorio(ctx context.Context, deleteSave, deleteStore bool) {
	s.t.Helper()
	for _, service := range []string{"bridge", "factorio"} {
		output, err := s.compose("stop", service).CombinedOutput()
		if err != nil {
			s.t.Fatalf("stop %s: %v\n%s", service, err, output)
		}
	}
	if deleteSave {
		if err := os.Remove(filepath.Join(s.dataDir, "saves", "kubetorio.zip")); err != nil && !os.IsNotExist(err) {
			s.t.Fatalf("delete save: %v", err)
		}
	}
	if deleteStore {
		if err := os.Remove(filepath.Join(s.dataDir, "layout", "layout.db")); err != nil && !os.IsNotExist(err) {
			s.t.Fatalf("delete layout store: %v", err)
		}
	}
	if output, err := s.compose("start", "factorio").CombinedOutput(); err != nil {
		s.t.Fatalf("start factorio: %v\n%s", err, output)
	}
	if output, err := s.compose("start", "bridge").CombinedOutput(); err != nil {
		s.t.Fatalf("start bridge: %v\n%s", err, output)
	}
	s.dial(ctx)
}

func (s *stack) composeLogs() string {
	output, err := s.compose("logs", "--no-color", "--tail", "200").CombinedOutput()
	if err != nil {
		return string(output) + "\n(compose logs: " + err.Error() + ")"
	}
	return string(output)
}

func podsInNamespace(snapshot oracle.Snapshot, namespace string) []oracle.Entity {
	var pods []oracle.Entity
	for _, entity := range snapshot.Entities {
		if entity.Tags["role"] == "pod" && entity.Tags["namespace"] == namespace {
			pods = append(pods, entity)
		}
	}
	sort.Slice(pods, func(i, j int) bool { return pods[i].Key < pods[j].Key })
	return pods
}

func nodesIn(snapshot oracle.Snapshot) []oracle.Entity {
	var nodes []oracle.Entity
	for _, entity := range snapshot.Entities {
		if entity.Tags["role"] == "node" {
			nodes = append(nodes, entity)
		}
	}
	return nodes
}

func podKeys(pods []oracle.Entity) map[string]bool {
	keys := make(map[string]bool, len(pods))
	for _, pod := range pods {
		keys[pod.Key] = true
	}
	return keys
}

func hasBadge(entity oracle.Entity, badge string) bool {
	for _, candidate := range entity.Badges {
		if candidate == badge {
			return true
		}
	}
	return false
}

// layoutSignature captures everything that defines the rendered layout while
// excluding per-process and per-resync state (generation, appearance render
// ids, surface/chunk counters). It is the equality oracle for the restart and
// cold-start scenarios.
type layoutSignature struct {
	Entities map[string]entityLayout `json:"entities"`
	Zones    map[string]zoneLayout   `json:"zones"`
}

type entityLayout struct {
	Proto    string            `json:"proto"`
	Position oracle.Position   `json:"position"`
	Label    string            `json:"label"`
	Dir      int               `json:"dir"`
	Tags     map[string]string `json:"tags,omitempty"`
}

type zoneLayout struct {
	Rect  oracle.Rect  `json:"rect"`
	Label string       `json:"label"`
	Flags []string     `json:"flags,omitempty"`
	Tint  *oracle.Tint `json:"tint,omitempty"`
}

func signatureOf(snapshot oracle.Snapshot) string {
	signature := layoutSignature{
		Entities: make(map[string]entityLayout, len(snapshot.Entities)),
		Zones:    make(map[string]zoneLayout, len(snapshot.Zones)),
	}
	for key, entity := range snapshot.Entities {
		signature.Entities[key] = entityLayout{
			Proto:    entity.Proto,
			Position: entity.Position,
			Dir:      entity.Dir,
		}
	}
	for id, zone := range snapshot.Zones {
		signature.Zones[id] = zoneLayout{Rect: zone.Rect}
	}
	encoded, err := json.Marshal(signature)
	if err != nil {
		return fmt.Sprintf("signature error: %v", err)
	}
	return string(encoded)
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func readModVersion(t *testing.T, root string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "mod", "kubetorio", "info.json"))
	if err != nil {
		t.Fatalf("read mod info: %v", err)
	}
	var info struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatalf("parse mod info: %v", err)
	}
	if info.Version == "" {
		t.Fatal("mod info has no version")
	}
	return info.Version
}

func requireCommand(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Fatalf("%s is required on PATH", name)
	}
}

func requireFile(t *testing.T, path, hint string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s: %v (%s)", path, err, hint)
	}
}

func firstEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate RCON port: %v", err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}
