// Command protodoc generates docs/PROTOCOL.md from internal/protocol.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

func main() {
	out := flag.String("o", "", "output file (default stdout)")
	flag.Parse()

	doc := protocol.Markdown()
	if *out == "" {
		fmt.Print(doc)
		return
	}
	if err := os.WriteFile(*out, []byte(doc), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "protodoc:", err)
		os.Exit(1)
	}
}
