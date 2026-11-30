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
	Type       OpType
	Key        string
	Value      int64
	Time       time.Time
	WriterTxID uint64 // Optional explicit writer txID if known by the test harness or storage engine
}

func (op Operation) String() string {
	if op.WriterTxID != 0 {
		return fmt.Sprintf("%s(%s, %d, writer=T%d)", op.Type, op.Key, op.Value, op.WriterTxID)
	}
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
// It creates an immutable deep copy of rec and its Ops slice ([RULE:AtomicSaves]).
func (h *History) Record(rec *TxRecord) {
	if rec == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	cloned := *rec
	if rec.Ops != nil {
		cloned.Ops = make([]Operation, len(rec.Ops))
		copy(cloned.Ops, rec.Ops)
	}
	h.records = append(h.records, &cloned)
}

// Records returns an immutable snapshot deep-copy of all recorded transactions.
func (h *History) Records() []*TxRecord {
	h.mu.Lock()
	defer h.mu.Unlock()

	cp := make([]*TxRecord, len(h.records))
	for i, rec := range h.records {
		cloned := *rec
		if rec.Ops != nil {
			cloned.Ops = make([]Operation, len(rec.Ops))
			copy(cloned.Ops, rec.Ops)
		}
		cp[i] = &cloned
	}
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

// KeyWriteInfo tracks a write operation on a key, its value, installation time, and lifecycle status.
type KeyWriteInfo struct {
	TxID           uint64
	Val            int64
	Time           time.Time
	TxStartTime    time.Time
	TxEndTime      time.Time
	Status         TxStatus
	IsIntermediate bool
}

type readResolution struct {
	writerTxID     uint64
	versionIdx     int
	isAborted      bool
	isIntermediate bool
	isInitial      bool
}

// resolveReadVersion resolves which transaction and version a read operation observed.
// It uses explicit WriterTxID if present, or deterministic temporal interval matching across version chains.
func resolveReadVersion(
	k string,
	v int64,
	readTime time.Time,
	readerTxID uint64,
	explicitWriter uint64,
	committedWrites []KeyWriteInfo,
	abortedWrites []KeyWriteInfo,
	intermediateWrites []KeyWriteInfo,
	abortedTxIDs map[uint64]bool,
) readResolution {
	if explicitWriter != 0 {
		if abortedTxIDs[explicitWriter] {
			return readResolution{writerTxID: explicitWriter, versionIdx: -1, isAborted: true}
		}
		for _, iw := range intermediateWrites {
			if iw.TxID == explicitWriter && iw.Val == v {
				return readResolution{writerTxID: explicitWriter, versionIdx: -1, isIntermediate: true}
			}
		}
		for idx, cw := range committedWrites {
			if cw.TxID == explicitWriter {
				return readResolution{writerTxID: explicitWriter, versionIdx: idx}
			}
		}
		return readResolution{writerTxID: explicitWriter, versionIdx: -1, isInitial: true}
	}

	// 1. Search committed versions matching value v
	matchingIndices := make([]int, 0, len(committedWrites))
	for idx, cw := range committedWrites {
		if cw.Val == v {
			matchingIndices = append(matchingIndices, idx)
		}
	}

	if len(matchingIndices) > 0 {
		if !readTime.IsZero() {
			// Find interval [ValidFrom, ValidTo) containing readTime
			for _, idx := range matchingIndices {
				cw := committedWrites[idx]
				validFrom := cw.Time
				var validTo time.Time
				if idx+1 < len(committedWrites) {
					validTo = committedWrites[idx+1].Time
				}

				if !readTime.Before(validFrom) && (validTo.IsZero() || readTime.Before(validTo)) {
					return readResolution{writerTxID: cw.TxID, versionIdx: idx}
				}
			}

			// If not strictly inside an interval, pick the latest matching version with ValidFrom <= readTime
			var bestIdx = -1
			for _, idx := range matchingIndices {
				cw := committedWrites[idx]
				if !readTime.Before(cw.Time) {
					bestIdx = idx
				}
			}
			if bestIdx >= 0 {
				return readResolution{writerTxID: committedWrites[bestIdx].TxID, versionIdx: bestIdx}
			}

			// If readTime is before all matching committed versions, check if an aborted/intermediate write happened before readTime
			for _, aw := range abortedWrites {
				if aw.Val == v && !readTime.Before(aw.Time) {
					return readResolution{writerTxID: aw.TxID, versionIdx: -1, isAborted: true}
				}
			}
			for _, iw := range intermediateWrites {
				if iw.Val == v && !readTime.Before(iw.Time) {
					return readResolution{writerTxID: iw.TxID, versionIdx: -1, isIntermediate: true}
				}
			}

			// Fallback to earliest matching committed version (closest future write)
			firstIdx := matchingIndices[0]
			return readResolution{writerTxID: committedWrites[firstIdx].TxID, versionIdx: firstIdx}
		}

		if len(matchingIndices) == 1 {
			idx := matchingIndices[0]
			return readResolution{writerTxID: committedWrites[idx].TxID, versionIdx: idx}
		}
		lastIdx := matchingIndices[len(matchingIndices)-1]
		return readResolution{writerTxID: committedWrites[lastIdx].TxID, versionIdx: lastIdx}
	}

	// 2. Value not written by any committed transaction: check aborted writes (G1a)
	for _, aw := range abortedWrites {
		if aw.Val == v {
			return readResolution{writerTxID: aw.TxID, versionIdx: -1, isAborted: true}
		}
	}

	// 3. Check intermediate writes (G1b)
	for _, iw := range intermediateWrites {
		if iw.Val == v {
			return readResolution{writerTxID: iw.TxID, versionIdx: -1, isIntermediate: true}
		}
	}

	// 4. Initial version
	return readResolution{writerTxID: 0, versionIdx: -1, isInitial: true}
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

	committedWrites := make(map[string][]KeyWriteInfo)
	abortedWrites := make(map[string][]KeyWriteInfo)
	intermediateWrites := make(map[string][]KeyWriteInfo)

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
		writesPerKey := make(map[string][]Operation)
		for _, op := range rec.Ops {
			if op.Type == OpWrite {
				opTime := op.Time
				if opTime.IsZero() {
					opTime = rec.EndTime
					if opTime.IsZero() {
						opTime = rec.StartTime
					}
				}
				opCopy := op
				opCopy.Time = opTime
				writesPerKey[op.Key] = append(writesPerKey[op.Key], opCopy)
			}
		}

		for k, ops := range writesPerKey {
			if rec.Status == TxAborted {
				for _, op := range ops {
					abortedWrites[k] = append(abortedWrites[k], KeyWriteInfo{
						TxID:           rec.TxID,
						Val:            op.Value,
						Time:           op.Time,
						TxStartTime:    rec.StartTime,
						TxEndTime:      rec.EndTime,
						Status:         TxAborted,
						IsIntermediate: false,
					})
				}
			} else {
				// Committed transaction
				if len(ops) > 1 {
					for _, op := range ops[:len(ops)-1] {
						intermediateWrites[k] = append(intermediateWrites[k], KeyWriteInfo{
							TxID:           rec.TxID,
							Val:            op.Value,
							Time:           op.Time,
							TxStartTime:    rec.StartTime,
							TxEndTime:      rec.EndTime,
							Status:         TxCommitted,
							IsIntermediate: true,
						})
					}
				}

				finalOp := ops[len(ops)-1]
				installTime := finalOp.Time
				if installTime.IsZero() {
					installTime = rec.EndTime
					if installTime.IsZero() {
						installTime = rec.StartTime
					}
				}
				committedWrites[k] = append(committedWrites[k], KeyWriteInfo{
					TxID:           rec.TxID,
					Val:            finalOp.Value,
					Time:           installTime,
					TxStartTime:    rec.StartTime,
					TxEndTime:      rec.EndTime,
					Status:         TxCommitted,
					IsIntermediate: false,
				})
			}
		}
	}

	// Order writes chronologically for deterministic version sequencing
	for k := range committedWrites {
		sort.SliceStable(committedWrites[k], func(i, j int) bool {
			if !committedWrites[k][i].Time.Equal(committedWrites[k][j].Time) {
				return committedWrites[k][i].Time.Before(committedWrites[k][j].Time)
			}
			return committedWrites[k][i].TxID < committedWrites[k][j].TxID
		})
	}
	for k := range abortedWrites {
		sort.SliceStable(abortedWrites[k], func(i, j int) bool {
			return abortedWrites[k][i].Time.Before(abortedWrites[k][j].Time)
		})
	}
	for k := range intermediateWrites {
		sort.SliceStable(intermediateWrites[k], func(i, j int) bool {
			return intermediateWrites[k][i].Time.Before(intermediateWrites[k][j].Time)
		})
	}

	// 1. Check G1a (Aborted Read) & G1b (Intermediate Read)
	for _, rec := range records {
		if rec.Status != TxCommitted {
			continue // Only committed readers create observable isolation anomalies
		}
		for _, op := range rec.Ops {
			if op.Type == OpRead {
				readTime := op.Time
				if readTime.IsZero() {
					readTime = rec.StartTime
					if readTime.IsZero() {
						readTime = rec.EndTime
					}
				}

				res := resolveReadVersion(
					op.Key,
					op.Value,
					readTime,
					rec.TxID,
					op.WriterTxID,
					committedWrites[op.Key],
					abortedWrites[op.Key],
					intermediateWrites[op.Key],
					abortedTxIDs,
				)

				if res.writerTxID != rec.TxID {
					if res.isAborted {
						rep.Anomalies = append(rep.Anomalies, Anomaly{
							Code: "G1a",
							Description: fmt.Sprintf("Aborted Read: T%d read value %d on key %q written by aborted T%d",
								rec.TxID, op.Value, op.Key, res.writerTxID),
						})
					}
					if res.isIntermediate {
						rep.Anomalies = append(rep.Anomalies, Anomaly{
							Code: "G1b",
							Description: fmt.Sprintf("Intermediate Read: T%d read non-final intermediate value %d on key %q from T%d",
								rec.TxID, op.Value, op.Key, res.writerTxID),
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

	// 2a. Add ww (Write-Write) version order edges
	for k, writes := range committedWrites {
		for i := 0; i < len(writes)-1; i++ {
			w1 := writes[i]
			w2 := writes[i+1]
			if w1.TxID != w2.TxID {
				dsg.AddEdge(Edge{
					FromTxID: w1.TxID,
					ToTxID:   w2.TxID,
					Type:     EdgeWW,
					Key:      k,
					ValFrom:  w1.Val,
					ValTo:    w2.Val,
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
				readTime := op.Time
				if readTime.IsZero() {
					readTime = rj.StartTime
					if readTime.IsZero() {
						readTime = rj.EndTime
					}
				}

				writes := committedWrites[op.Key]
				res := resolveReadVersion(
					op.Key,
					op.Value,
					readTime,
					rj.TxID,
					op.WriterTxID,
					writes,
					abortedWrites[op.Key],
					intermediateWrites[op.Key],
					abortedTxIDs,
				)

				// wr edge
				if !res.isInitial && !res.isAborted && !res.isIntermediate && res.writerTxID != rj.TxID && committedTxIDs[res.writerTxID] {
					dsg.AddEdge(Edge{
						FromTxID: res.writerTxID,
						ToTxID:   rj.TxID,
						Type:     EdgeWR,
						Key:      op.Key,
						ValFrom:  op.Value,
						ValTo:    op.Value,
					})
				}

				// rw edge (anti-dependency)
				if !res.isInitial && res.versionIdx >= 0 {
					for _, successor := range writes[res.versionIdx+1:] {
						if successor.TxID != rj.TxID {
							dsg.AddEdge(Edge{
								FromTxID: rj.TxID,
								ToTxID:   successor.TxID,
								Type:     EdgeRW,
								Key:      op.Key,
								ValFrom:  op.Value,
								ValTo:    successor.Val,
							})
						}
					}
				} else if res.isInitial {
					for _, successor := range writes {
						if successor.TxID != rj.TxID {
							dsg.AddEdge(Edge{
								FromTxID: rj.TxID,
								ToTxID:   successor.TxID,
								Type:     EdgeRW,
								Key:      op.Key,
								ValFrom:  op.Value,
								ValTo:    successor.Val,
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
