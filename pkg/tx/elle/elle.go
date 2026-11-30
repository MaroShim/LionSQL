package elle

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// OpType represents the type of data operation within a transaction.
type OpType int

const (
	OpRead OpType = iota
	OpWrite
)

func (o OpType) String() string {
	switch o {
	case OpRead:
		return "r"
	case OpWrite:
		return "w"
	default:
		return "?"
	}
}

// Operation represents an individual read or write access on a specific key.
type Operation struct {
	Type  OpType
	Key   string
	Value int64
	Time  time.Time
}

func (op Operation) String() string {
	return fmt.Sprintf("%s(%s, %d)", op.Type, op.Key, op.Value)
}

// TxStatus tracks whether a transaction successfully committed or rolled back.
type TxStatus int

const (
	TxCommitted TxStatus = iota
	TxAborted
)

func (s TxStatus) String() string {
	switch s {
	case TxCommitted:
		return "COMMIT"
	case TxAborted:
		return "ABORT"
	default:
		return "UNKNOWN"
	}
}

// TxRecord represents the full execution lifecycle and operation trace of a transaction.
type TxRecord struct {
	TxID      uint64
	StartTime time.Time
	EndTime   time.Time
	Status    TxStatus
	Ops       []Operation
}

// History collects execution records from concurrent transactions for post-mortem DSG analysis.
type History struct {
	mu      sync.Mutex
	records []*TxRecord
}

// NewHistory creates an empty transaction history collector.
func NewHistory() *History {
	return &History{
		records: make([]*TxRecord, 0, 1024),
	}
}

// Record appends a completed transaction record to the history thread-safely.
func (h *History) Record(rec *TxRecord) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, rec)
}

// Records returns a shallow copy of all recorded transactions.
func (h *History) Records() []*TxRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	cp := make([]*TxRecord, len(h.records))
	copy(cp, h.records)
	return cp
}

// EdgeType classifies the dependency between two transactions in the Direct Serialization Graph.
type EdgeType string

const (
	EdgeWR EdgeType = "wr" // Read-From: Tj reads a value written by Ti
	EdgeWW EdgeType = "ww" // Overwrite: Tj installs a newer version over Ti's version
	EdgeRW EdgeType = "rw" // Anti-dependency: Ti reads a version, and Tj later overwrites it
)

// Edge represents a directed dependency from FromTxID to ToTxID.
type Edge struct {
	FromTxID uint64
	ToTxID   uint64
	Type     EdgeType
	Key      string
	ValFrom  int64
	ValTo    int64
}

func (e Edge) String() string {
	return fmt.Sprintf("T%d --(%s on %s: %d -> %d)--> T%d", e.FromTxID, e.Type, e.Key, e.ValFrom, e.ValTo, e.ToTxID)
}

// Anomaly records an isolation violation detected by the Elle analyzer.
type Anomaly struct {
	Code        string   // e.g. "G0", "G1a", "G1b", "G1c", "G2-item"
	Description string   // Human-readable diagnostic description
	Cycle       []uint64 // Transaction IDs forming the cycle (if applicable)
	Edges       []Edge   // Graph edges involved in the anomaly
}

func (a Anomaly) String() string {
	if len(a.Cycle) > 0 {
		return fmt.Sprintf("[%s Anomaly] %s (Cycle: %v)", a.Code, a.Description, a.Cycle)
	}
	return fmt.Sprintf("[%s Anomaly] %s", a.Code, a.Description)
}

// Report encapsulates the findings of an Elle history analysis.
type Report struct {
	TotalTxs     int
	CommittedTxs int
	AbortedTxs   int
	Anomalies    []Anomaly
}

// HasAnomalies returns true if any isolation violations were detected.
func (r Report) HasAnomalies() bool {
	return len(r.Anomalies) > 0
}

// Summary returns a concise summary of the transaction verification.
func (r Report) Summary() string {
	if len(r.Anomalies) == 0 {
		return fmt.Sprintf("Elle Verification PASS: %d committed, %d aborted, 0 anomalies detected",
			r.CommittedTxs, r.AbortedTxs)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Elle Verification DEFECT: %d anomalies detected across %d committed txs:\n",
		len(r.Anomalies), r.CommittedTxs)
	for i, a := range r.Anomalies {
		fmt.Fprintf(&sb, "  [%d] %s\n", i+1, a.String())
	}
	return sb.String()
}

// DirectSerializationGraph represents the dependency graph across committed transactions.
type DirectSerializationGraph struct {
	Nodes map[uint64]*TxRecord
	Edges map[uint64]map[uint64][]Edge // From -> To -> Edges
}

// NewDSG initializes an empty Direct Serialization Graph.
func NewDSG() *DirectSerializationGraph {
	return &DirectSerializationGraph{
		Nodes: make(map[uint64]*TxRecord),
		Edges: make(map[uint64]map[uint64][]Edge),
	}
}

// AddEdge inserts a directed dependency edge into the graph.
func (g *DirectSerializationGraph) AddEdge(e Edge) {
	if e.FromTxID == e.ToTxID {
		return // Self-edges within the same transaction are not cross-tx anomalies
	}
	toM, ok := g.Edges[e.FromTxID]
	if !ok {
		toM = make(map[uint64][]Edge)
		g.Edges[e.FromTxID] = toM
	}
	// Deduplicate identical edges
	for _, existing := range toM[e.ToTxID] {
		if existing.Type == e.Type && existing.Key == e.Key && existing.ValFrom == e.ValFrom && existing.ValTo == e.ValTo {
			return
		}
	}
	toM[e.ToTxID] = append(toM[e.ToTxID], e)
}

// Analyze processes the transaction history and detects G0, G1a, G1b, G1c, and G2 anomalies.
func (h *History) Analyze() Report {
	records := h.Records()
	rep := Report{
		TotalTxs: len(records),
	}

	txMap := make(map[uint64]*TxRecord, len(records))
	abortedTxIDs := make(map[uint64]bool)
	committedTxIDs := make(map[uint64]bool)

	// Key -> Value -> WriterTxID
	// Tracks which transaction wrote which value on which key
	keyValWriter := make(map[string]map[int64]uint64)
	// Key -> Value -> intermediate?
	keyValIntermediate := make(map[string]map[int64]bool)

	type keyWriteInfo struct {
		txID uint64
		val  int64
		time time.Time
	}

	keyWrites := make(map[string][]keyWriteInfo)

	for _, rec := range records {
		txMap[rec.TxID] = rec
		if rec.Status == TxCommitted {
			rep.CommittedTxs++
			committedTxIDs[rec.TxID] = true
		} else {
			rep.AbortedTxs++
			abortedTxIDs[rec.TxID] = true
		}

		// Track writes per key in this tx
		writesPerKey := make(map[string][]int64)
		for _, op := range rec.Ops {
			if op.Type == OpWrite {
				writesPerKey[op.Key] = append(writesPerKey[op.Key], op.Value)
				if _, ok := keyValWriter[op.Key]; !ok {
					keyValWriter[op.Key] = make(map[int64]uint64)
					keyValIntermediate[op.Key] = make(map[int64]bool)
				}
				keyValWriter[op.Key][op.Value] = rec.TxID
			}
		}

		// Check intermediate writes (if tx wrote multiple values to the same key, all but the last are intermediate)
		for k, vals := range writesPerKey {
			if len(vals) > 1 {
				for _, v := range vals[:len(vals)-1] {
					keyValIntermediate[k][v] = true
				}
			}
			// Only the final write per key is committed and installed into the database
			if rec.Status == TxCommitted && len(vals) > 0 {
				finalVal := vals[len(vals)-1]
				writeTime := rec.EndTime
				for _, op := range rec.Ops {
					if op.Type == OpWrite && op.Key == k && op.Value == finalVal && !op.Time.IsZero() {
						writeTime = op.Time
						break
					}
				}
				keyWrites[k] = append(keyWrites[k], keyWriteInfo{
					txID: rec.TxID,
					val:  finalVal,
					time: writeTime,
				})
			}
		}
	}

	// 1. Check G1a (Aborted Read) & G1b (Intermediate Read)
	for _, rec := range records {
		if rec.Status != TxCommitted {
			continue // Only committed readers create observable anomalies
		}
		for _, op := range rec.Ops {
			if op.Type == OpRead {
				writerTxID, hasWriter := keyValWriter[op.Key][op.Value]
				if hasWriter && writerTxID != rec.TxID {
					if abortedTxIDs[writerTxID] {
						rep.Anomalies = append(rep.Anomalies, Anomaly{
							Code: "G1a",
							Description: fmt.Sprintf("Aborted Read: T%d read value %d on key %q written by aborted T%d",
								rec.TxID, op.Value, op.Key, writerTxID),
						})
					}
					if keyValIntermediate[op.Key][op.Value] {
						rep.Anomalies = append(rep.Anomalies, Anomaly{
							Code: "G1b",
							Description: fmt.Sprintf("Intermediate Read: T%d read non-final intermediate value %d on key %q from T%d",
								rec.TxID, op.Value, op.Key, writerTxID),
						})
					}
				}
			}
		}
	}

	// 2. Build Direct Serialization Graph (DSG) across committed transactions
	dsg := NewDSG()
	for _, rec := range records {
		if rec.Status == TxCommitted {
			dsg.Nodes[rec.TxID] = rec
		}
	}

	// Order keyWrites chronologically
	for k := range keyWrites {
		sort.SliceStable(keyWrites[k], func(i, j int) bool {
			return keyWrites[k][i].time.Before(keyWrites[k][j].time)
		})
	}

	// 2a. Add ww (Write-Write) version order edges
	for k, writes := range keyWrites {
		for i := 0; i < len(writes)-1; i++ {
			w1 := writes[i]
			w2 := writes[i+1]
			if w1.txID != w2.txID {
				dsg.AddEdge(Edge{
					FromTxID: w1.txID,
					ToTxID:   w2.txID,
					Type:     EdgeWW,
					Key:      k,
					ValFrom:  w1.val,
					ValTo:    w2.val,
				})
			}
		}
	}

	// 2b. Add wr (Read-From) and rw (Anti-dependency) edges
	for _, rj := range records {
		if rj.Status != TxCommitted {
			continue
		}
		for _, op := range rj.Ops {
			if op.Type == OpRead {
				writes := keyWrites[op.Key]
				writerTxID, hasCommittedWriter := keyValWriter[op.Key][op.Value]

				// wr edge
				if hasCommittedWriter && writerTxID != rj.TxID && committedTxIDs[writerTxID] {
					dsg.AddEdge(Edge{
						FromTxID: writerTxID,
						ToTxID:   rj.TxID,
						Type:     EdgeWR,
						Key:      op.Key,
						ValFrom:  op.Value,
						ValTo:    op.Value,
					})
				}

				// rw edge (anti-dependency)
				if hasCommittedWriter && committedTxIDs[writerTxID] {
					// op.Value was written by writerTxID. Find successors in keyWrites
					foundIdx := -1
					for idx, w := range writes {
						if w.val == op.Value && w.txID == writerTxID {
							foundIdx = idx
							break
						}
					}
					if foundIdx >= 0 {
						for _, successor := range writes[foundIdx+1:] {
							if successor.txID != rj.TxID {
								dsg.AddEdge(Edge{
									FromTxID: rj.TxID,
									ToTxID:   successor.txID,
									Type:     EdgeRW,
									Key:      op.Key,
									ValFrom:  op.Value,
									ValTo:    successor.val,
								})
							}
						}
					}
				} else {
					// Initial version (not written by any committed transaction in history)
					// Any committed write to this key is a successor version
					for _, successor := range writes {
						if successor.txID != rj.TxID {
							dsg.AddEdge(Edge{
								FromTxID: rj.TxID,
								ToTxID:   successor.txID,
								Type:     EdgeRW,
								Key:      op.Key,
								ValFrom:  op.Value,
								ValTo:    successor.val,
							})
						}
					}
				}
			}
		}
	}

	// 3. Find Cycles in DSG (G0, G1c, G2)
	cycles := dsg.FindAllSimpleCycles()
	for _, cycle := range cycles {
		edges := dsg.GetEdgesAlongCycle(cycle)
		hasRW := false
		hasWR := false
		hasWW := false

		for _, e := range edges {
			switch e.Type {
			case EdgeRW:
				hasRW = true
			case EdgeWR:
				hasWR = true
			case EdgeWW:
				hasWW = true
			}
		}

		if hasRW {
			// Contains anti-dependency: G2-item (Write Skew anomaly)
			rep.Anomalies = append(rep.Anomalies, Anomaly{
				Code:        "G2",
				Description: fmt.Sprintf("Anti-dependency cycle (Write Skew / G2): %s", cycleToString(cycle)),
				Cycle:       cycle,
				Edges:       edges,
			})
		} else if hasWW && !hasWR {
			// Pure write-write cycle: G0 (Dirty Write)
			rep.Anomalies = append(rep.Anomalies, Anomaly{
				Code:        "G0",
				Description: fmt.Sprintf("Dirty Write cycle (G0): %s", cycleToString(cycle)),
				Cycle:       cycle,
				Edges:       edges,
			})
		} else if hasWR && !hasWW {
			// Pure read-from cycle: G1c (Circular Information Flow)
			rep.Anomalies = append(rep.Anomalies, Anomaly{
				Code:        "G1c",
				Description: fmt.Sprintf("Circular Information Flow cycle (G1c): %s", cycleToString(cycle)),
				Cycle:       cycle,
				Edges:       edges,
			})
		} else {
			// Mixed ww/wr cycle
			rep.Anomalies = append(rep.Anomalies, Anomaly{
				Code:        "G-Cycle",
				Description: fmt.Sprintf("Serialization cycle (ww+wr): %s", cycleToString(cycle)),
				Cycle:       cycle,
				Edges:       edges,
			})
		}
	}

	return rep
}

func cycleToString(cycle []uint64) string {
	strs := make([]string, len(cycle))
	for i, id := range cycle {
		strs[i] = fmt.Sprintf("T%d", id)
	}
	return strings.Join(strs, " -> ")
}

// FindAllSimpleCycles extracts all elementary directed cycles in the graph.
func (g *DirectSerializationGraph) FindAllSimpleCycles() [][]uint64 {
	var cycles [][]uint64
	visited := make(map[uint64]bool)
	inStack := make(map[uint64]bool)
	stack := make([]uint64, 0, 16)

	var dfs func(u uint64)
	dfs = func(u uint64) {
		visited[u] = true
		inStack[u] = true
		stack = append(stack, u)

		for v := range g.Edges[u] {
			if inStack[v] {
				// Cycle detected: extract subslice from v to end
				cycleStart := -1
				for i, node := range stack {
					if node == v {
						cycleStart = i
						break
					}
				}
				if cycleStart >= 0 {
					cycle := make([]uint64, len(stack[cycleStart:]))
					copy(cycle, stack[cycleStart:])
					cycle = append(cycle, v) // close cycle
					cycles = append(cycles, cycle)
				}
			} else if !visited[v] {
				dfs(v)
			}
		}

		stack = stack[:len(stack)-1]
		inStack[u] = false
	}

	// Sort node IDs for deterministic traversal
	nodeIDs := make([]uint64, 0, len(g.Nodes))
	for id := range g.Nodes {
		nodeIDs = append(nodeIDs, id)
	}
	sort.Slice(nodeIDs, func(i, j int) bool { return nodeIDs[i] < nodeIDs[j] })

	for _, u := range nodeIDs {
		if !visited[u] {
			dfs(u)
		}
	}

	return cycles
}

// GetEdgesAlongCycle returns the sequence of edges connecting the nodes in the cycle.
func (g *DirectSerializationGraph) GetEdgesAlongCycle(cycle []uint64) []Edge {
	if len(cycle) < 2 {
		return nil
	}
	edges := make([]Edge, 0, len(cycle)-1)
	for i := 0; i < len(cycle)-1; i++ {
		u := cycle[i]
		v := cycle[i+1]
		if toM, ok := g.Edges[u]; ok {
			if eList, ok2 := toM[v]; ok2 && len(eList) > 0 {
				edges = append(edges, eList[0])
			}
		}
	}
	return edges
}
