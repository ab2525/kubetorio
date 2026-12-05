// Command kubetorio is the bridge between a Factorio headless server and
// Kubernetes. This is the M0 skeleton: it performs the /kt-hello handshake;
// informers, the world model and the RCON reconciler arrive with the
// milestone tickets.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/rcon"
)

const version = "0.0.0-dev"

const (
	defaultRCONAddr = "127.0.0.1:27015"
	retryInterval   = 2 * time.Second
)

type rconOptions struct {
	addr         string
	password     string
	timeout      time.Duration
	maxPacketLen int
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
	default:
		return fmt.Errorf("unknown command %q (try %q)", args[0], "kubetorio help")
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `kubetorio bridge `+version+`

Usage:
  kubetorio                 print the bridge version
  kubetorio hello [flags]   call /kt-hello and print the JSON reply
  kubetorio run [flags]     handshake, then run until interrupted

RCON flags:
  --rcon-addr string        Factorio RCON address (env KUBETORIO_RCON_ADDR, default "127.0.0.1:27015")
  --rcon-password string    Factorio RCON password (env KUBETORIO_RCON_PASSWORD)
  --timeout duration        per-connection RCON timeout (default 5s)
  --rcon-max-packet-size int
                            maximum RCON packet size in bytes (default 1048586)

hello also accepts --wait duration to retry connecting until the timeout.`)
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
	if err := fs.Parse(args); err != nil {
		return err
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

	<-ctx.Done()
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
