// udptool is the throwaway UDP receiver/sender for spike S10.
// It is built for linux/amd64 and run inside the headless container so the
// mod's localhost traffic never leaves the container's loopback.
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"sort"
	"sync/atomic"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fatalf("usage: udptool recv|send [flags]")
	}
	switch os.Args[1] {
	case "recv":
		recv(os.Args[2:])
	case "send":
		send(os.Args[2:])
	default:
		fatalf("unknown mode %q", os.Args[1])
	}
}

func recv(args []string) {
	fs := flag.NewFlagSet("recv", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:34199", "listen address")
	rcvbuf := fs.Int("rcvbuf", 262144, "requested SO_RCVBUF")
	out := fs.String("out", "", "final JSON output path")
	delay := fs.Duration("delay", 0, "pause before reading")
	fs.Parse(args)

	conn, err := net.ListenUDP("udp4", mustResolve(*addr))
	if err != nil {
		fatalf("listen: %v", err)
	}
	if err := conn.SetReadBuffer(*rcvbuf); err != nil {
		fatalf("SO_RCVBUF: %v", err)
	}
	actual := 0
	if raw, err := conn.SyscallConn(); err == nil {
		_ = raw.Control(func(fd uintptr) {
			actual, _ = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF)
		})
	}
	fmt.Printf("listening %s SO_RCVBUF=%d\n", *addr, actual)
	if *delay > 0 {
		fmt.Printf("delaying reads for %s\n", *delay)
		time.Sleep(*delay)
	}

	var packets, bytes, bad, maxLen atomic.Uint64
	var firstNs, lastNs atomic.Int64
	seqs := make(map[uint64]struct{}, 1<<20)
	done := make(chan struct{})

	go func() {
		buf := make([]byte, 2*1024*1024)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			n, _, err := conn.ReadFromUDP(buf)
			if err != nil {
				select {
				case <-done:
					return
				default:
				}
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				fmt.Printf("read error: %v\n", err)
				continue
			}
			now := time.Now().UnixNano()
			packets.Add(1)
			bytes.Add(uint64(n))
			if uint64(n) > maxLen.Load() {
				maxLen.Store(uint64(n))
			}
			if firstNs.Load() == 0 {
				firstNs.Store(now)
			}
			lastNs.Store(now)
			if n >= 8 {
				seq := binary.LittleEndian.Uint64(buf[:8])
				if _, dup := seqs[seq]; dup {
					bad.Add(1)
				}
				seqs[seq] = struct{}{}
			} else {
				bad.Add(1)
			}
		}
	}()

	fmt.Println("ready")
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	<-sig
	close(done)
	time.Sleep(600 * time.Millisecond)

	list := make([]uint64, 0, len(seqs))
	for seq := range seqs {
		list = append(list, seq)
	}
	sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
	missing := uint64(0)
	if len(list) > 0 {
		for seq := list[0]; seq <= list[len(list)-1]; seq++ {
			if _, ok := seqs[seq]; !ok {
				missing++
			}
		}
	}
	span := time.Duration(lastNs.Load()-firstNs.Load()) * time.Nanosecond
	line := fmt.Sprintf(`{"packets":%d,"bytes":%d,"unique_seq":%d,"duplicates_or_bad":%d,"missing_seq":%d,"max_datagram":%d,"first_seq":%d,"last_seq":%d,"span_ms":%d,"rcvbuf":%d}`,
		packets.Load(), bytes.Load(), len(list), bad.Load(), missing,
		maxLen.Load(), firstSeq(list), lastSeq(list), span.Milliseconds(), actual)
	fmt.Println("FINAL " + line)
	if *out != "" {
		if err := os.WriteFile(*out, []byte(line+"\n"), 0o644); err != nil {
			fatalf("write %s: %v", *out, err)
		}
	}
}

func send(args []string) {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:34198", "target address")
	size := fs.Int("size", 512, "datagram size")
	count := fs.Int("count", 1, "datagrams to send")
	gap := fs.Duration("gap", 0, "delay between datagrams")
	fs.Parse(args)

	conn, err := net.Dial("udp4", *addr)
	if err != nil {
		fatalf("dial: %v", err)
	}
	defer conn.Close()
	buf := make([]byte, *size)
	for i := 0; i < *count; i++ {
		binary.LittleEndian.PutUint64(buf, uint64(i+1))
		for j := 8; j < len(buf); j++ {
			buf[j] = 'y'
		}
		if _, err := conn.Write(buf); err != nil {
			fatalf("write: %v", err)
		}
		if *gap > 0 {
			time.Sleep(*gap)
		}
	}
}

func mustResolve(addr string) *net.UDPAddr {
	u, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		fatalf("resolve %s: %v", addr, err)
	}
	return u
}

func firstSeq(list []uint64) uint64 {
	if len(list) == 0 {
		return 0
	}
	return list[0]
}

func lastSeq(list []uint64) uint64 {
	if len(list) == 0 {
		return 0
	}
	return list[len(list)-1]
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
