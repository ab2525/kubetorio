// The e2e tests live next to the scenario entry points. The module path stays
// under the bridge module prefix so the harness can import bridge/internal.
module github.com/ab2525/kubetorio/bridge/e2e

go 1.21

require github.com/ab2525/kubetorio/bridge v0.0.0

replace github.com/ab2525/kubetorio/bridge => ../../bridge
