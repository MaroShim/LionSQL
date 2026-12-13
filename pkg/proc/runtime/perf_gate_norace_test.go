//go:build !race

package runtime_test

// Without -race, baseline throughput is 80,000-150,000 TPS; keep the strict 6,000 TPS regression floor.
const transferFundsPerfGateMinTPS = 6000.0
