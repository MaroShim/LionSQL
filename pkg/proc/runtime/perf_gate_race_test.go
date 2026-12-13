//go:build race

package runtime_test

// Under full `go test -race ./...` multi-package parallel load, CPU contention with 30+ concurrent
// test binaries can temporarily reduce throughput to ~4,000-5,500 TPS (vs 17k-22k standalone).
// A 2,500 TPS floor still catches real lock convoys/sleeps while preventing parallel -race flakes.
const transferFundsPerfGateMinTPS = 2500.0
