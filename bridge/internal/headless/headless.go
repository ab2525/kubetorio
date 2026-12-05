// Package headless starts the pinned Factorio headless server in Docker and
// drives it over RCON. Integration tests use it as the process harness; the
// oracle package owns the dump schema and comparisons.
package headless

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/rcon"
)

const (
	defaultPassword = "kubetorio"
	defaultPlatform = "linux/amd64"
)

// ErrNotConfigured means the integration-test image was not supplied. Plain
// unit-test runs leave KUBETORIO_FACTORIO_IMAGE unset and skip the headless
// test; CI sets it explicitly.
var ErrNotConfigured = errors.New("headless: KUBETORIO_FACTORIO_IMAGE is not set")

// Options configures a headless server. Zero values use environment
// variables and repository defaults.
type Options struct {
	Image        string
	ModZip       string
	RCONPassword string
	// TestHookFile is appended to the production mod's control.lua in a
	// temporary extraction. It lets tests seed storage without putting test
	// commands in the shipped mod.
	TestHookFile   string
	StartupTimeout time.Duration
	DockerBinary   string
	Platform       string
}

// Server is one running headless Factorio container.
type Server struct {
	Addr string

	client    *rcon.Client
	container string
	docker    string
	tempDir   string
}

// Start launches the pinned server, waits for RCON and verifies /kt-hello.
// The caller must Close the returned server.
func Start(ctx context.Context, opts Options) (*Server, error) {
	image := firstNonEmpty(opts.Image, os.Getenv("KUBETORIO_FACTORIO_IMAGE"))
	if image == "" {
		return nil, ErrNotConfigured
	}
	password := firstNonEmpty(opts.RCONPassword, os.Getenv("KUBETORIO_RCON_PASSWORD"), defaultPassword)
	docker := firstNonEmpty(opts.DockerBinary, "docker")
	platform := firstNonEmpty(opts.Platform, defaultPlatform)

	modZip, err := resolveModZip(opts.ModZip)
	if err != nil {
		return nil, err
	}
	testHook := opts.TestHookFile
	if testHook != "" {
		if _, err := os.Stat(testHook); err != nil {
			return nil, fmt.Errorf("headless: test hook: %w", err)
		}
	}

	tempDir, err := os.MkdirTemp("", "kubetorio-headless-")
	if err != nil {
		return nil, fmt.Errorf("headless: create temp mod directory: %w", err)
	}
	keepTemp := false
	defer func() {
		if !keepTemp {
			_ = os.RemoveAll(tempDir)
		}
	}()

	if testHook == "" {
		if err := copyFile(modZip, filepath.Join(tempDir, filepath.Base(modZip))); err != nil {
			return nil, fmt.Errorf("headless: copy mod zip: %w", err)
		}
	} else {
		if err := extractModZip(modZip, tempDir); err != nil {
			return nil, fmt.Errorf("headless: extract mod zip: %w", err)
		}
		if err := appendFile(filepath.Join(tempDir, protocol.ModName, "control.lua"), testHook); err != nil {
			return nil, fmt.Errorf("headless: append test hook: %w", err)
		}
	}
	if err := writeModList(filepath.Join(tempDir, "mod-list.json")); err != nil {
		return nil, fmt.Errorf("headless: write mod-list.json: %w", err)
	}

	port, err := freePort()
	if err != nil {
		return nil, fmt.Errorf("headless: allocate RCON port: %w", err)
	}
	container := fmt.Sprintf("kubetorio-headless-%d-%d", os.Getpid(), time.Now().UnixNano())
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	args := []string{
		"run", "-d",
		"--name", container,
		"--platform", platform,
		"--label", "kubetorio.headless=1",
		"-e", "RCON_BIND=0.0.0.0:27015",
		"-e", "RCON_PASSWORD=" + password,
		"-p", "127.0.0.1:" + strconv.Itoa(port) + ":27015",
		"-v", tempDir + ":/opt/factorio/mods",
		image,
	}
	if output, err := exec.CommandContext(ctx, docker, args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("headless: docker run: %w\n%s", err, strings.TrimSpace(string(output)))
	}

	keepContainer := false
	defer func() {
		if !keepContainer {
			removeContainer(docker, container)
		}
	}()

	timeout := opts.StartupTimeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	startupCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dialer := rcon.Dialer{
		Addr:     addr,
		Password: password,
		Options: rcon.Options{
			Timeout:      5 * time.Second,
			MaxPacketLen: rcon.DefaultMaxPacketLen,
		},
		RetryInterval: 250 * time.Millisecond,
	}
	client, err := dialer.Dial(startupCtx)
	if err != nil {
		return nil, fmt.Errorf("headless: wait for RCON: %w\nserver logs:\n%s", err, containerLogs(docker, container))
	}

	lastHello := ""
	for {
		raw, execErr := client.Execute("/kt-hello")
		if execErr == nil {
			if _, parseErr := protocol.ParseHello(raw); parseErr == nil {
				break
			} else {
				lastHello = parseErr.Error()
			}
		} else {
			lastHello = execErr.Error()
		}

		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-startupCtx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			_ = client.Close()
			return nil, fmt.Errorf("headless: wait for /kt-hello: %w (last: %s)\nserver logs:\n%s",
				startupCtx.Err(), lastHello, containerLogs(docker, container))
		case <-timer.C:
		}
	}

	keepTemp = true
	keepContainer = true
	return &Server{
		Addr:      addr,
		client:    client,
		container: container,
		docker:    docker,
		tempDir:   tempDir,
	}, nil
}

// Execute runs one RCON command and returns its response body.
func (s *Server) Execute(command string) (string, error) {
	return s.client.Execute(command)
}

// DumpPage fetches and parses one /kt-dump page. An empty cursor requests
// the first page.
func (s *Server) DumpPage(kubeContext, cursor string) (oracle.Dump, error) {
	if kubeContext == "" || strings.ContainsAny(kubeContext, " \t\r\n") {
		return oracle.Dump{}, fmt.Errorf("headless: invalid kube context %q", kubeContext)
	}
	command := "/kt-dump " + kubeContext
	if cursor != "" {
		command += " " + cursor
	}
	raw, err := s.Execute(command)
	if err != nil {
		return oracle.Dump{}, fmt.Errorf("headless: %s: %w", command, err)
	}
	dump, err := oracle.Parse(raw)
	if err != nil {
		return oracle.Dump{}, fmt.Errorf("headless: %s: %w", command, err)
	}
	return dump, nil
}

// Dump fetches all pages of a context and merges them into a Snapshot.
func (s *Server) Dump(kubeContext string) (oracle.Snapshot, error) {
	var pages []oracle.Dump
	cursor := ""
	for pageCount := 0; pageCount < 10000; pageCount++ {
		page, err := s.DumpPage(kubeContext, cursor)
		if err != nil {
			return oracle.Snapshot{}, err
		}
		pages = append(pages, page)
		if page.Done {
			return oracle.Merge(pages)
		}
		if page.NextCursor == nil {
			return oracle.Snapshot{}, fmt.Errorf("headless: page %d has no next cursor", page.Cursor)
		}
		cursor = strconv.Itoa(*page.NextCursor)
	}
	return oracle.Snapshot{}, fmt.Errorf("headless: /kt-dump exceeded 10000 pages")
}

// PollEvents drains the mod outbox and decodes the returned event batch.
func (s *Server) PollEvents() ([]protocol.Event, error) {
	raw, err := s.Execute("/kt-poll")
	if err != nil {
		return nil, fmt.Errorf("headless: /kt-poll: %w", err)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '[' {
		return nil, fmt.Errorf("headless: /kt-poll returned non-array %q", raw)
	}
	events, err := protocol.DecodeEvents(trimmed)
	if err != nil {
		return nil, fmt.Errorf("headless: /kt-poll: %w", err)
	}
	return events, nil
}

// Logs returns the container's current logs.
func (s *Server) Logs() string {
	if s == nil || s.docker == "" {
		return ""
	}
	return containerLogs(s.docker, s.container)
}

// Close stops the container and removes its temporary mod directory.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	var errs []string
	if s.client != nil {
		if err := s.client.Close(); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if s.container != "" {
		if err := removeContainer(s.docker, s.container); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if s.tempDir != "" {
		if err := os.RemoveAll(s.tempDir); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func resolveModZip(configured string) (string, error) {
	if configured == "" {
		configured = os.Getenv("KUBETORIO_MOD_ZIP")
	}
	if configured == "" {
		root := repositoryRoot()
		raw, err := os.ReadFile(filepath.Join(root, "mod", "kubetorio", "info.json"))
		if err != nil {
			return "", fmt.Errorf("headless: read mod info: %w", err)
		}
		var info struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(raw, &info); err != nil {
			return "", fmt.Errorf("headless: parse mod info: %w", err)
		}
		if info.Version == "" {
			return "", fmt.Errorf("headless: mod info has no version")
		}
		configured = filepath.Join(root, "dist", "kubetorio_"+info.Version+".zip")
	}
	if _, err := os.Stat(configured); err != nil {
		return "", fmt.Errorf("headless: mod zip %s: %w (run make mod-zip)", configured, err)
	}
	return configured, nil
}

func writeModList(path string) error {
	type entry struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	entries := []entry{
		{Name: "base", Enabled: true},
		{Name: "kubetorio", Enabled: true},
	}
	entries = append(entries,
		entry{Name: "elevated-rails", Enabled: false},
		entry{Name: "quality", Enabled: false},
		entry{Name: "recycler", Enabled: false},
		entry{Name: "space-age", Enabled: false},
	)
	raw, err := json.MarshalIndent(struct {
		Mods []entry `json:"mods"`
	}{Mods: entries}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func extractModZip(zipPath, dst string) error {
	archive, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer archive.Close()

	for _, file := range archive.File {
		target := filepath.Join(dst, filepath.FromSlash(file.Name))
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, file.Mode()); err != nil {
				return err
			}
			continue
		}
		if !file.Mode().IsRegular() {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		src, err := file.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, file.Mode())
		if err != nil {
			_ = src.Close()
			return err
		}
		_, copyErr := io.Copy(out, src)
		closeErr := out.Close()
		_ = src.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func appendFile(dst, src string) error {
	hook, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(dst, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if _, err := file.Write(append([]byte("\n\n"), hook...)); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func removeContainer(docker, container string) error {
	output, err := exec.Command(docker, "rm", "-f", container).CombinedOutput()
	if err != nil && !strings.Contains(string(output), "No such container") {
		return fmt.Errorf("docker rm -f %s: %w: %s", container, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func containerLogs(docker, container string) string {
	output, err := exec.Command(docker, "logs", container).CombinedOutput()
	if err != nil {
		return strings.TrimSpace(string(output)) + "\n(docker logs: " + err.Error() + ")"
	}
	return strings.TrimSpace(string(output))
}

func repositoryRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "."
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
