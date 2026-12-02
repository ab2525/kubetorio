// Command kubetorio is the bridge between a Factorio headless server and
// Kubernetes. This is the bootstrap skeleton; behavior arrives with the
// milestone tickets.
package main

import (
	"fmt"
	"io"
	"os"
)

const version = "0.0.0-dev"

func run(w io.Writer) {
	fmt.Fprintln(w, "kubetorio bridge", version)
}

func main() {
	run(os.Stdout)
}
