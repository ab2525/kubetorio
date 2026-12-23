// Command kubetorio is the bridge between a Factorio headless server and
// Kubernetes. It performs the /kt-hello handshake, polls the mod outbox and,
// in observe mode, reconciles the rendered world from live informer state. With
// --floor it draws a factory floor snapshot file instead of a cluster.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/fixture"
	"github.com/ab2525/kubetorio/bridge/internal/poller"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/rcon"
	"github.com/ab2525/kubetorio/bridge/internal/world"
)

const version = "0.0.0-dev"

const (
	defaultRCONAddr     = "127.0.0.1:27015"
	defaultPollInterval = poller.DefaultInterval
	retryInterval       = 2 * time.Second
)

type rconOptions struct {
	addr         string
	password     string
	timeout      time.Duration
	maxPacketLen int
	pollInterval time.Duration
}

func run(w io.Writer) {
	fmt.Fprintln(w, "kubetorio bridge", version)
}

func main() {
	if err := execute(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "kubetorio:", err)
		os.Exit(1)
	}
}

func execute(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		run(stdout)
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		printUsage(stdout)
		return nil
	case "version", "-v", "--version":
		run(stdout)
		return nil
	case "hello":
		return helloCommand(args[1:], stdout)
	case "run":
		return runCommand(args[1:], stdout)
	case "render-fixture":
		return renderFixtureCommand(args[1:], stdout)
	default:
		return fmt.Errorf("unknown command %q (try %q)", args[0], "kubetorio help")
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `kubetorio bridge `+version+`

Usage:
  kubetorio                 print the bridge version
  kubetorio hello [flags]   call /kt-hello and print the JSON reply
  kubetorio run [flags]     handshake, poll events until interrupted
                            (or, with --config, reconcile a live cluster;
                            with --floor, a factory floor snapshot file)
  kubetorio render-fixture --fixture FILE [flags]
                            apply a YAML world fixture through /kt-apply

RCON flags:
  --rcon-addr string        Factorio RCON address (env KUBETORIO_RCON_ADDR, default "127.0.0.1:27015")
  --rcon-password string    Factorio RCON password (env KUBETORIO_RCON_PASSWORD)
  --timeout duration        per-connection RCON timeout (default 5s)
  --rcon-max-packet-size int
                            maximum RCON packet size in bytes (default 1048586)

run also accepts --poll-interval duration (env KUBETORIO_POLL_INTERVAL,
default 250ms) and polls /kt-poll for game events. With --config FILE
(env KUBETORIO_CONFIG) it runs the observe-mode informer/model/layout/render/
world/RCON pipeline for the single configured context. --layout-store PATH
(env KUBETORIO_LAYOUT_STORE) overrides the bbolt location, --surface-label
sets the context surface label, and --status-debounce sets the per-entity
status delay (default 200ms). With --floor FILE (env KUBETORIO_FLOOR) it draws
the snapshot file on its own surface instead, without Kubernetes and without
polling events, and follows the file as it is replaced. hello also accepts
--wait duration to retry connecting until the timeout.

render-fixture reads a YAML world file (ctx, label, zones, entities, links)
and applies it as idempotent surface.ensure, zone.upsert, ent.upsert and
link.upsert ops. It accepts --max-command-bytes int (default 3500), --seq uint
(default 1) and --wait duration.`)
}

func addRCONFlags(fs *flag.FlagSet, opts *rconOptions) {
	fs.StringVar(&opts.addr, "rcon-addr", envOrDefault("KUBETORIO_RCON_ADDR", defaultRCONAddr), "Factorio RCON address")
	fs.StringVar(&opts.password, "rcon-password", os.Getenv("KUBETORIO_RCON_PASSWORD"), "Factorio RCON password")
	fs.DurationVar(&opts.timeout, "timeout", 5*time.Second, "per-connection RCON timeout")
	fs.IntVar(&opts.maxPacketLen, "rcon-max-packet-size", int(rcon.DefaultMaxPacketLen), "maximum RCON packet size in bytes")
}

func helloCommand(args []string, stdout io.Writer) error {
	opts := rconOptions{}
	var wait time.Duration
	fs := flag.NewFlagSet("hello", flag.ContinueOnError)
	addRCONFlags(fs, &opts)
	fs.DurationVar(&wait, "wait", 0, "retry connecting for this long before failing")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx := context.Background()
	if wait > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, wait)
		defer cancel()
	}

	client, err := dial(ctx, opts, wait > 0)
	if err != nil {
		return err
	}
	defer client.Close()

	hello, raw, err := fetchHello(client)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, raw)
	return hello.CheckCompatible()
}

func runCommand(args []string, stdout io.Writer) error {
	opts := rconOptions{}
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	addRCONFlags(fs, &opts)
	fs.DurationVar(&opts.pollInterval, "poll-interval", envDurationOrDefault("KUBETORIO_POLL_INTERVAL", defaultPollInterval), "interval between /kt-poll calls")
	var live liveOptions
	var floorPath string
	fs.StringVar(&floorPath, "floor", os.Getenv("KUBETORIO_FLOOR"), "factory floor snapshot file to draw instead of a cluster")
	fs.StringVar(&live.configPath, "config", os.Getenv("KUBETORIO_CONFIG"), "context config file; enables live observe reconciliation")
	fs.StringVar(&live.layoutStore, "layout-store", os.Getenv("KUBETORIO_LAYOUT_STORE"), "bbolt layout store path (default: user config dir)")
	fs.StringVar(&live.surfaceLabel, "surface-label", os.Getenv("KUBETORIO_SURFACE_LABEL"), "surface label for the context")
	fs.DurationVar(&live.statusDebounce, "status-debounce", envDurationOrDefault("KUBETORIO_STATUS_DEBOUNCE", world.DefaultStatusDebounce), "per-entity status debounce")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if floorPath != "" && live.configPath != "" {
		return fmt.Errorf("run: --floor and --config cannot be used together; run one bridge for each")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client, err := dial(ctx, opts, true)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer client.Close()

	hello, _, err := fetchHello(client)
	if err != nil {
		return err
	}
	if err := hello.CheckCompatible(); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "kubetorio bridge %s: mod %s %s, protocol %s\n",
		version, hello.Mod, hello.ModVersion, hello.ProtocolVersion)

	if floorPath != "" {
		return runFloor(ctx, client, hello, floorPath, stdout)
	}
	live.pollInterval = opts.pollInterval
	if live.configPath != "" {
		return runLive(ctx, client, hello, live, stdout)
	}

	interval := opts.pollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	eventPoller := &poller.Poller{
		Client:   client,
		Interval: interval,
		Handle: func(events []protocol.Event) {
			for _, event := range events {
				printEvent(stdout, event)
			}
		},
	}
	fmt.Fprintf(stdout, "polling %s every %s\n", poller.PollCommand, interval)
	return eventPoller.Run(ctx)
}

func printEvent(w io.Writer, event protocol.Event) {
	raw, err := json.Marshal(event)
	if err != nil {
		fmt.Fprintf(w, "event %s: encode: %v\n", event.EventName(), err)
		return
	}
	fmt.Fprintln(w, string(raw))
}

func renderFixtureCommand(args []string, stdout io.Writer) error {
	opts := rconOptions{}
	var fixturePath string
	var maxCommandBytes int
	var seq uint64
	var wait time.Duration
	fs := flag.NewFlagSet("render-fixture", flag.ContinueOnError)
	addRCONFlags(fs, &opts)
	fs.StringVar(&fixturePath, "fixture", "", "YAML world file to apply (required)")
	fs.IntVar(&maxCommandBytes, "max-command-bytes", protocol.DefaultMaxCommandBytes, "maximum encoded /kt-apply payload in bytes")
	fs.Uint64Var(&seq, "seq", 1, "sequence number for the first envelope")
	fs.DurationVar(&wait, "wait", 0, "retry connecting for this long before failing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fixturePath == "" {
		return fmt.Errorf("render-fixture: --fixture is required")
	}

	world, err := fixture.Load(fixturePath)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dialCtx := ctx
	if wait > 0 {
		var cancel context.CancelFunc
		dialCtx, cancel = context.WithTimeout(ctx, wait)
		defer cancel()
	}

	client, err := dial(dialCtx, opts, wait > 0)
	if err != nil {
		return err
	}
	defer client.Close()

	hello, _, err := fetchHello(client)
	if err != nil {
		return err
	}
	if err := hello.CheckCompatible(); err != nil {
		return err
	}

	commands, err := fixture.Apply(ctx, client, world, fixture.ApplyOptions{
		Seq:             seq,
		MaxCommandBytes: maxCommandBytes,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "applied %s to context %s in %d /kt-apply command(s)\n",
		fixturePath, world.Ctx, commands)
	return nil
}

func dial(ctx context.Context, opts rconOptions, retry bool) (*rcon.Client, error) {
	rconOpts := rcon.Options{
		Timeout:      opts.timeout,
		MaxPacketLen: int32(opts.maxPacketLen),
	}
	if !retry {
		return rcon.Dial(opts.addr, opts.password, rconOpts)
	}
	dialer := rcon.Dialer{
		Addr:          opts.addr,
		Password:      opts.password,
		Options:       rconOpts,
		RetryInterval: retryInterval,
	}
	return dialer.Dial(ctx)
}

func fetchHello(client *rcon.Client) (protocol.Hello, string, error) {
	raw, err := client.Execute("/kt-hello")
	if err != nil {
		return protocol.Hello{}, "", err
	}
	hello, err := protocol.ParseHello(raw)
	if err != nil {
		return protocol.Hello{}, raw, err
	}
	return hello, raw, nil
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envDurationOrDefault(key string, fallback time.Duration) time.Duration {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return fallback
	}
	return parsed
}
