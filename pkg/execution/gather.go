package execution

import (
	"context"
	"fmt"
	"io"
	"math"
	"runtime"
	"strings"
	"sync"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

type scanJob struct {
	slab    []byte
	offsets []uint32 // len = numRows + 1; row i is slab[offsets[i]:offsets[i+1]]
	rows    []storage.Row
	hasRaw  bool
}

func (j *scanJob) Reset() {
	if cap(j.slab) > 256*1024 {
		// Drop oversized LOB slabs rather than pinning large buffers in sync.Pool ([RULE:BoundedBuffers]).
		j.slab = nil
	} else {
		j.slab = j.slab[:0]
	}
	j.offsets = j.offsets[:0]
	if cap(j.rows) > 0 {
		clear(j.rows[:cap(j.rows)])
		j.rows = j.rows[:0]
	}
	j.hasRaw = false
}

var scanJobPool = sync.Pool{
	New: func() any {
		return &scanJob{
			slab:    make([]byte, 0, 64*1024),
			offsets: make([]uint32, 0, 257),
			rows:    make([]storage.Row, 0, 1024),
		}
	},
}

// GatherIterator is a parallel execution operator (Intra-Query Multi-Core Parallelism)
// that coordinates multiple worker goroutines scanning, filtering, and decoding table chunks
// in parallel and gathers the resulting tuple chunks for parent Volcano operators.
// MaxWorkerLocalGroupByKeys caps per-worker local GROUP BY hash table growth in GatherIterator;
// high-cardinality queries exceeding this bound spill remaining rows to chunkCh ([RULE:BoundedBuffers]).
const MaxWorkerLocalGroupByKeys = 8192

var (
	olapWorkerSemMu sync.Mutex
	olapWorkerSem   = make(chan struct{}, defaultMaxParallelOLAPWorkers())
)

func defaultMaxParallelOLAPWorkers() int {
	n := runtime.NumCPU() * 2
	if n < 2 {
		n = 2
	}
	return n
}

// SetMaxParallelOLAPWorkers configures the global parallel OLAP worker cap
// (typically 50-70% of SessionPool.MaxWorkers) so parallel scans cannot starve single-row OLTP queries.
func SetMaxParallelOLAPWorkers(maxWorkers int) {
	if maxWorkers < 2 {
		maxWorkers = 2
	}
	olapWorkerSemMu.Lock()
	defer olapWorkerSemMu.Unlock()
	if cap(olapWorkerSem) != maxWorkers {
		olapWorkerSem = make(chan struct{}, maxWorkers)
	}
}

// MaxParallelOLAPWorkers returns the current global parallel OLAP worker semaphore capacity.
func MaxParallelOLAPWorkers() int {
	olapWorkerSemMu.Lock()
	defer olapWorkerSemMu.Unlock()
	return cap(olapWorkerSem)
}

// AcquireParallelOLAPWorkers reserves 1..requested worker slots from the shared OLAP semaphore.
// The first slot blocks until available or ctx is cancelled; additional slots are acquired opportunistically.
func AcquireParallelOLAPWorkers(ctx context.Context, requested int) (int, func(), error) {
	if requested < 1 {
		requested = 1
	}
	olapWorkerSemMu.Lock()
	sem := olapWorkerSem
	olapWorkerSemMu.Unlock()

	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	}

	acquired := 1
	for acquired < requested {
		select {
		case sem <- struct{}{}:
			acquired++
		default:
			goto done
		}
	}
done:
	var once sync.Once
	release := func() {
		once.Do(func() {
			for i := 0; i < acquired; i++ {
				<-sem
			}
		})
	}
	return acquired, release, nil
}

type GatherIterator struct {
	tx           storage.Transaction
	tableName    string
	alias        string
	schema       *storage.TableSchema
	colIndexMap  *ColumnIndexMap
	requiredCols []int
	filterCond   string
	filterExpr   proc.Expr
	sessionVars  map[string]any
	arena        *storage.Arena
	dop               int
	parallelJoin      *ParallelJoinConfig
	parallelAgg       *ParallelAggConfig
	partialAggMu      sync.Mutex
	partialAggResults []*groupAccumulator

	cancel    context.CancelFunc
	wg        sync.WaitGroup
	chunkCh   chan *Chunk
	errCh     chan error
	curChunk  *Chunk
	curIdx         int
	eof            bool
	closeOnce      sync.Once
	releaseWorkers func()
}

// NewGatherIterator creates a new parallel GatherIterator.
func NewGatherIterator(tx storage.Transaction, tableName, alias string, schema *storage.TableSchema) *GatherIterator {
	if alias == "" {
		alias = tableName
	}
	return &GatherIterator{
		tx:          tx,
		tableName:   tableName,
		alias:       alias,
		schema:      schema,
		colIndexMap: NewColumnIndexMap(schema, alias),
	}
}

// SetDOP sets the Degree of Parallelism (number of parallel workers).
func (g *GatherIterator) SetDOP(dop int) {
	g.dop = dop
}

// SetArena configures an optional memory arena for zero-GC tuple allocation.
func (g *GatherIterator) SetArena(a *storage.Arena) {
	g.arena = a
}

// ParallelJoinConfig holds read-only build table and metadata for multi-worker parallel hash join.
type ParallelJoinConfig struct {
	IsFlatIntTable   bool
	FlatIntTable     []flatHashSlot
	FlatIntMask      int
	IntHashTable     map[int64][]hashMatch
	ProbeKeyIdx      int
	ProbeKey         string
	JoinColMap       *ColumnIndexMap
	JoinType         string // "INNER" or "LEFT"
	BuildRight       bool   // true if left is probe and right is build
	BuildColsCount   int
	ParsedJoinFilter proc.Expr
}

// SetParallelJoin configures parallel hash join probe pushdown for worker goroutines.
func (g *GatherIterator) SetParallelJoin(cfg *ParallelJoinConfig) {
	g.parallelJoin = cfg
}

// ParallelJoin returns the active parallel join configuration, if any.
func (g *GatherIterator) ParallelJoin() *ParallelJoinConfig {
	return g.parallelJoin
}

// ParallelAggConfig holds read-only aggregate specification for worker-local partial aggregation.
type ParallelAggConfig struct {
	TemplateAgg *AggregateIterator
}

// SetParallelAgg configures worker-local partial aggregation pushdown.
func (g *GatherIterator) SetParallelAgg(cfg *ParallelAggConfig) {
	g.parallelAgg = cfg
}

// PartialAggResults returns the per-worker partial accumulators after GatherIterator reaches EOF.
func (g *GatherIterator) PartialAggResults() []*groupAccumulator {
	g.partialAggMu.Lock()
	defer g.partialAggMu.Unlock()
	out := make([]*groupAccumulator, len(g.partialAggResults))
	copy(out, g.partialAggResults)
	return out
}

// SetRequiredCols configures selective column decoding for projection pushdown.
func (g *GatherIterator) SetRequiredCols(cols []int) {
	g.requiredCols = cols
}

// SetFilterCond configures a pushdown filter predicate for parallel evaluation across workers.
func (g *GatherIterator) SetFilterCond(cond string) {
	g.filterCond = strings.TrimSpace(cond)
	if g.filterCond != "" {
		if sqlutil.ContainsKeyword(g.filterCond, "SELECT", true) || sqlutil.ContainsKeyword(g.filterCond, "EXISTS", true) {
			g.filterCond = ""
			g.filterExpr = nil
			return
		}
		p := proc.NewParser(proc.NewLexer(g.filterCond))
		if expr := p.ParseExpr(); expr != nil && len(p.Errors()) == 0 {
			g.filterExpr = proc.FoldConstants(expr)
		}
	}
}

// SetSessionVars sets session variables for evaluating variable expressions in filter predicates.
func (g *GatherIterator) SetSessionVars(vars map[string]any) {
	g.sessionVars = vars
}

// EffectiveDOP calculates the actual worker count honoring MAXDOP, NumCPU/2 bounds, and minimum 1.
func (g *GatherIterator) EffectiveDOP() int {
	w := g.dop
	if w <= 0 {
		w = runtime.NumCPU() / 2
		if w < 1 {
			w = 1
		}
		if w > 8 {
			w = 8
		}
	}
	return w
}

// Open initializes the parallel worker pool and begins asynchronous chunk scanning.
func (g *GatherIterator) Open(ctx context.Context) error {
	if g.tx == nil {
		return fmt.Errorf("gather scan: transaction is nil")
	}
	g.colIndexMap = NewColumnIndexMap(g.schema, g.alias)
	g.curIdx = 0
	g.eof = false
	g.partialAggMu.Lock()
	g.partialAggResults = nil
	g.partialAggMu.Unlock()

	requested := g.EffectiveDOP()
	workers, releaseWorkers, acqErr := AcquireParallelOLAPWorkers(ctx, requested)
	if acqErr != nil {
		return acqErr
	}
	g.releaseWorkers = releaseWorkers

	workerCtx, cancel := context.WithCancel(ctx)
	g.cancel = cancel

	g.chunkCh = make(chan *Chunk, workers*2)
	g.errCh = make(chan error, workers+2)

	cursor, err := g.tx.Scan(g.tableName)
	if err != nil {
		cancel()
		if g.releaseWorkers != nil {
			g.releaseWorkers()
			g.releaseWorkers = nil
		}
		return fmt.Errorf("gather scan on %q: %w", g.tableName, err)
	}

	jobCh := make(chan *scanJob, workers*2)

	// 1. Feeder Goroutine: Reads raw byte records or storage rows without expensive decoding
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		defer close(jobCh)
		defer func() { _ = cursor.Close() }()

		batchCur, hasBatchRaw := cursor.(storage.RawBatchCursor)
		rawCur, hasRaw := cursor.(storage.RawTupleCursor)
		bufPtr := storage.GetTupleBuffer()
		defer storage.PutTupleBuffer(bufPtr)

		const batchSize = 1024
		const rawBatchSize = 256

		for {
			select {
			case <-workerCtx.Done():
				return
			default:
			}

			job := scanJobPool.Get().(*scanJob)
			job.Reset()
			job.hasRaw = hasBatchRaw || hasRaw

			var batchCount int
			var eof bool

			if hasBatchRaw {
				batchCount = batchCur.NextRawBatch(&job.slab, &job.offsets, rawBatchSize)
				if batchCount == 0 {
					eof = true
					if cErr := cursor.Err(); cErr != nil && cErr != io.EOF {
						select {
						case g.errCh <- cErr:
						default:
						}
					}
				}
			} else {
				if hasRaw {
					job.offsets = append(job.offsets, 0)
				}
				for batchCount < batchSize {
					if !cursor.Next() {
						eof = true
						if cErr := cursor.Err(); cErr != nil && cErr != io.EOF {
							select {
							case g.errCh <- cErr:
							default:
							}
						}
						break
					}

					if hasRaw {
						if rawCur.RawTupleBuffer(bufPtr) {
							job.slab = append(job.slab, *bufPtr...)
							job.offsets = append(job.offsets, uint32(len(job.slab)))
							batchCount++
						} else if rawData, ok := rawCur.RawTuple(); ok {
							job.slab = append(job.slab, rawData...)
							job.offsets = append(job.offsets, uint32(len(job.slab)))
							batchCount++
						}
					} else {
						row, rErr := cursor.Row()
						if rErr != nil {
							select {
							case g.errCh <- rErr:
							default:
							}
							eof = true
							break
						}
						job.rows = append(job.rows, row)
						batchCount++
					}
				}
			}

			if batchCount > 0 {
				select {
				case jobCh <- job:
				case <-workerCtx.Done():
					scanJobPool.Put(job)
					return
				}
			} else {
				scanJobPool.Put(job)
			}

			if eof {
				break
			}
		}
	}()

	// 2. Worker Pool: Multiple parallel workers evaluating filter expressions and decoding columns
	hasSelection := len(g.requiredCols) > 0 && g.schema != nil && len(g.requiredCols) < len(g.schema.Columns)
	var fastIntAgg *fastV2IntAggPlan
	if g.parallelAgg != nil && g.parallelAgg.TemplateAgg != nil && g.parallelJoin == nil && g.filterExpr == nil {
		fastIntAgg = buildFastV2IntAggPlan(g.schema, g.parallelAgg.TemplateAgg)
	}

	for w := 0; w < workers; w++ {
		g.wg.Add(1)
		workerArena := g.arena.NewSubArena()
		go func(wArena *storage.Arena) {
			defer g.wg.Done()

			var localAcc *groupAccumulator
			var localSlotMap map[uint64]*groupSlot
			var localIntMap map[int64]*groupAccumulator
			var localNullAcc *groupAccumulator
			var localOrderedAccs []*groupAccumulator
			var localMask uint64
			var localSpilled bool
			var localHasRows bool
			useLocalAgg := g.parallelAgg != nil && g.parallelAgg.TemplateAgg != nil
			if useLocalAgg {
				if len(g.parallelAgg.TemplateAgg.groupKeys) == 0 {
					localAcc = g.parallelAgg.TemplateAgg.newGroupAccumulator(Tuple{}, 0)
				} else if fastIntAgg != nil {
					localIntMap = make(map[int64]*groupAccumulator, 16)
				} else {
					localSlotMap = make(map[uint64]*groupSlot)
					localMask = (uint64(1) << len(g.parallelAgg.TemplateAgg.groupKeys)) - 1
				}
			}

			for job := range jobCh {
				var chunk *Chunk
				if !useLocalAgg || localSpilled {
					chunk = GetChunk()
				}
				abortWorker := func(err error) {
					select {
					case g.errCh <- err:
					default:
					}
					cancel()
					if chunk != nil {
						PutChunk(chunk)
					}
					scanJobPool.Put(job)
				}

				if job.hasRaw {
					numRaw := len(job.offsets) - 1
					if fastIntAgg != nil && useLocalAgg && !localSpilled {
						var vals [16]int64
						var nulls [16]bool
						tmpl := g.parallelAgg.TemplateAgg
						for ri := 0; ri < numRaw; ri++ {
							rawData := job.slab[job.offsets[ri]:job.offsets[ri+1]]
							if dErr := storage.DecodeV2IntColsInto(g.schema, rawData, fastIntAgg.slotForCol, vals[:], nulls[:]); dErr != nil {
								abortWorker(dErr)
								return
							}
							localHasRows = true
							var acc *groupAccumulator
							if !fastIntAgg.hasGroup {
								acc = localAcc
							} else if nulls[fastIntAgg.groupSlot] {
								if localNullAcc == nil {
									gVals := make([]any, len(g.schema.Columns))
									localNullAcc = tmpl.newGroupAccumulator(Tuple{Values: gVals, Index: g.colIndexMap}, 1)
									localOrderedAccs = append(localOrderedAccs, localNullAcc)
								}
								acc = localNullAcc
							} else {
								key := vals[fastIntAgg.groupSlot]
								acc = localIntMap[key]
								if acc == nil {
									gVals := make([]any, len(g.schema.Columns))
									gVals[fastIntAgg.groupColIdx] = key
									acc = tmpl.newGroupAccumulator(Tuple{Values: gVals, Index: g.colIndexMap}, 1)
									localIntMap[key] = acc
									localOrderedAccs = append(localOrderedAccs, acc)
									if len(localOrderedAccs) >= MaxWorkerLocalGroupByKeys {
										localSpilled = true
									}
								}
							}
							if aErr := fastIntAgg.accumulate(tmpl, acc, vals[:], nulls[:]); aErr != nil {
								abortWorker(aErr)
								return
							}
							if localSpilled {
								// Spill remaining rows in this job through standard path.
								for sri := ri + 1; sri < numRaw; sri++ {
									sRaw := job.slab[job.offsets[sri]:job.offsets[sri+1]]
									if chunk == nil {
										chunk = GetChunk()
									}
									var st Tuple
									if hasSelection {
										if row, dErr := storage.DecodeTupleSelectedWithArena(g.schema, sRaw, g.requiredCols, wArena); dErr == nil {
											st = FormatRowWithSelectedCols(row, g.schema, g.alias, g.colIndexMap, g.requiredCols, wArena)
										}
									}
									if st.IsNil() {
										cp := make([]byte, len(sRaw))
										copy(cp, sRaw)
										if lazy, lErr := storage.NewLazyTuple(g.schema, cp); lErr == nil {
											st = Tuple{Values: wArena.AllocAnySlice(len(g.schema.Columns)), Index: g.colIndexMap, Lazy: lazy}
										}
									}
									if !st.IsNil() {
										chunk.Tuples = append(chunk.Tuples, st)
									}
								}
								break
							}
						}
						if chunk != nil && len(chunk.Tuples) > 0 {
							select {
							case g.chunkCh <- chunk:
							case <-workerCtx.Done():
								PutChunk(chunk)
								scanJobPool.Put(job)
								return
							}
						} else if chunk != nil {
							PutChunk(chunk)
						}
						scanJobPool.Put(job)
						continue
					}
					for ri := 0; ri < numRaw; ri++ {
						rawData := job.slab[job.offsets[ri]:job.offsets[ri+1]]
						if g.filterExpr != nil {
							rawTuple := Tuple{
								Raw:    rawData,
								Schema: g.schema,
								Index:  g.colIndexMap,
							}
							matched, evalErr := EvalTupleBoolExprWithContextErr(rawTuple, g.filterExpr, nil, g.sessionVars)
							if evalErr != nil {
								abortWorker(evalErr)
								return
							}
							if !matched {
								continue
							}
						}

						var t Tuple
						if hasSelection {
							if row, dErr := storage.DecodeTupleSelectedWithArena(g.schema, rawData, g.requiredCols, wArena); dErr == nil {
								t = FormatRowWithSelectedCols(row, g.schema, g.alias, g.colIndexMap, g.requiredCols, wArena)
							}
						}
						if t.IsNil() {
							// LazyTuple retains raw bytes beyond scanJobPool.Put(job), except in
							// non-spilled global aggregation where accumulateTuple never retains t.
							lazyBytes := rawData
							if !useLocalAgg || localSpilled || len(g.parallelAgg.TemplateAgg.groupKeys) > 0 {
								lazyBytes = make([]byte, len(rawData))
								copy(lazyBytes, rawData)
							}
							if lazy, lErr := storage.NewLazyTuple(g.schema, lazyBytes); lErr == nil {
								var vals []any
								if wArena != nil {
									vals = wArena.AllocAnySlice(len(g.schema.Columns))
								} else {
									vals = make([]any, len(g.schema.Columns))
								}
								t = Tuple{
									Values: vals,
									Index:  g.colIndexMap,
									Lazy:   lazy,
								}
							}
						}

						if !t.IsNil() {
							if useLocalAgg && !localSpilled {
								localHasRows = true
								accFn := func(target Tuple) error {
									if len(g.parallelAgg.TemplateAgg.groupKeys) == 0 {
										return g.parallelAgg.TemplateAgg.accumulateTuple(localAcc, target)
									}
									if _, accErr := g.parallelAgg.TemplateAgg.accumulateTupleSlotHash(target, localMask, localSlotMap, &localOrderedAccs); accErr != nil {
										return accErr
									}
									if len(localOrderedAccs) >= MaxWorkerLocalGroupByKeys {
										localSpilled = true
									}
									return nil
								}
								if g.parallelJoin != nil {
									if jErr := g.probeJoinMatches(t, wArena, accFn); jErr != nil {
										abortWorker(jErr)
										return
									}
								} else if accErr := accFn(t); accErr != nil {
									abortWorker(accErr)
									return
								}
								continue
							}
							if chunk == nil {
								chunk = GetChunk()
							}
							if g.parallelJoin != nil {
								if jErr := g.probeAndAppendJoinTuple(chunk, t, wArena); jErr != nil {
									abortWorker(jErr)
									return
								}
							} else {
								chunk.Tuples = append(chunk.Tuples, t)
							}
							if chunk.Len() >= DefaultChunkSize {
								select {
								case g.chunkCh <- chunk:
									chunk = GetChunk()
								case <-workerCtx.Done():
									PutChunk(chunk)
									scanJobPool.Put(job)
									return
								}
							}
						}
					}
				} else {
					for _, row := range job.rows {
						var t Tuple
						if hasSelection {
							t = FormatRowWithSelectedCols(row, g.schema, g.alias, g.colIndexMap, g.requiredCols, wArena)
						} else {
							t = FormatRowWithArena(row, g.schema, g.alias, g.colIndexMap, wArena)
						}
						if g.filterExpr != nil {
							matched, evalErr := EvalTupleBoolExprWithContextErr(t, g.filterExpr, nil, g.sessionVars)
							if evalErr != nil {
								abortWorker(evalErr)
								return
							}
							if !matched {
								continue
							}
						}
						if useLocalAgg && !localSpilled {
							localHasRows = true
							if len(g.parallelAgg.TemplateAgg.groupKeys) > 0 && localSlotMap == nil {
								localSlotMap = make(map[uint64]*groupSlot)
								localMask = (uint64(1) << len(g.parallelAgg.TemplateAgg.groupKeys)) - 1
							}
							accFn := func(target Tuple) error {
								if len(g.parallelAgg.TemplateAgg.groupKeys) == 0 {
									return g.parallelAgg.TemplateAgg.accumulateTuple(localAcc, target)
								}
								if _, accErr := g.parallelAgg.TemplateAgg.accumulateTupleSlotHash(target, localMask, localSlotMap, &localOrderedAccs); accErr != nil {
									return accErr
								}
								if len(localOrderedAccs) >= MaxWorkerLocalGroupByKeys {
									localSpilled = true
								}
								return nil
							}
							if g.parallelJoin != nil {
								if jErr := g.probeJoinMatches(t, wArena, accFn); jErr != nil {
									abortWorker(jErr)
									return
								}
							} else if accErr := accFn(t); accErr != nil {
								abortWorker(accErr)
								return
							}
							continue
						}
						if chunk == nil {
							chunk = GetChunk()
						}
						if g.parallelJoin != nil {
							if jErr := g.probeAndAppendJoinTuple(chunk, t, wArena); jErr != nil {
								abortWorker(jErr)
								return
							}
						} else {
							chunk.Tuples = append(chunk.Tuples, t)
						}
						if chunk.Len() >= DefaultChunkSize {
							select {
							case g.chunkCh <- chunk:
								chunk = GetChunk()
							case <-workerCtx.Done():
								PutChunk(chunk)
								return
							}
						}
					}
				}

				scanJobPool.Put(job)

				if chunk != nil {
					if chunk.Len() > 0 {
						select {
						case g.chunkCh <- chunk:
						case <-workerCtx.Done():
							PutChunk(chunk)
							return
						}
					} else {
						PutChunk(chunk)
					}
				}
			}

			if useLocalAgg && localHasRows {
				g.partialAggMu.Lock()
				if len(g.parallelAgg.TemplateAgg.groupKeys) == 0 {
					g.partialAggResults = append(g.partialAggResults, localAcc)
				} else {
					g.partialAggResults = append(g.partialAggResults, localOrderedAccs...)
				}
				g.partialAggMu.Unlock()
			}
		}(workerArena)
	}

	// 3. Collector Sentinel: Closes chunkCh when all workers finish ([RULE:ZeroOrphan])
	go func() {
		g.wg.Wait()
		releaseWorkers()
		close(g.chunkCh)
	}()

	return nil
}

// NextChunk pulls the next parallel chunk of tuples from worker channels into dest.
func (g *GatherIterator) NextChunk(ctx context.Context, dest *Chunk) error {
	if dest == nil {
		return fmt.Errorf("gather next chunk: nil destination")
	}
	dest.Reset()

	if g.eof {
		return io.EOF
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case chunk, ok := <-g.chunkCh:
		if !ok {
			g.eof = true
			select {
			case err := <-g.errCh:
				if err != nil && err != io.EOF {
					return err
				}
			default:
			}
			return io.EOF
		}

		dest.Tuples = append(dest.Tuples[:0], chunk.Tuples...)
		PutChunk(chunk)
		return nil
	}
}

// Next pulls a single tuple, streaming from the active parallel chunk.
func (g *GatherIterator) Next(ctx context.Context) (Tuple, error) {
	if g.curChunk == nil {
		g.curChunk = GetChunk()
		g.curIdx = 0
	}

	if g.curIdx >= g.curChunk.Len() {
		err := g.NextChunk(ctx, g.curChunk)
		if err != nil {
			return Tuple{}, err
		}
		g.curIdx = 0
	}

	if g.curIdx < g.curChunk.Len() {
		t := g.curChunk.Tuples[g.curIdx]
		g.curIdx++
		return t, nil
	}

	return Tuple{}, io.EOF
}

// Close terminates all background workers and releases channel and pool resources.
func (g *GatherIterator) Close() error {
	g.closeOnce.Do(func() {
		if g.cancel != nil {
			g.cancel()
		}
		g.wg.Wait()
		if g.releaseWorkers != nil {
			g.releaseWorkers()
		}
		if g.curChunk != nil {
			PutChunk(g.curChunk)
			g.curChunk = nil
		}
		// Drain any remaining chunks in chunkCh
		if g.chunkCh != nil {
			for c := range g.chunkCh {
				PutChunk(c)
			}
		}
	})
	return nil
}

// EarlyAbort terminates all background workers and releases channel and pool resources immediately.
func (g *GatherIterator) EarlyAbort() {
	_ = g.Close()
}

// Schema returns the output column names for this operator.
func (g *GatherIterator) Schema() []string {
	if g.parallelJoin != nil && g.parallelJoin.JoinColMap != nil {
		return g.parallelJoin.JoinColMap.Columns()
	}
	if g.colIndexMap != nil {
		return g.colIndexMap.cols
	}
	if g.schema != nil {
		cols := make([]string, len(g.schema.Columns))
		for i, c := range g.schema.Columns {
			cols[i] = c.Name
		}
		return cols
	}
	return nil
}

// ColIndexMap returns the column index map for O(1) resolution and join composition.
func (g *GatherIterator) ColIndexMap() *ColumnIndexMap {
	if g.parallelJoin != nil && g.parallelJoin.JoinColMap != nil {
		return g.parallelJoin.JoinColMap
	}
	return g.colIndexMap
}

func (g *GatherIterator) probeAndAppendJoinTuple(chunk *Chunk, t Tuple, arena *storage.Arena) error {
	return g.probeJoinMatches(t, arena, func(merged Tuple) error {
		chunk.Tuples = append(chunk.Tuples, merged)
		return nil
	})
}

func (g *GatherIterator) probeJoinMatches(t Tuple, arena *storage.Arena, onMatch func(Tuple) error) error {
	cfg := g.parallelJoin
	if cfg == nil {
		return onMatch(t)
	}
	val, ok := t.GetIdx(cfg.ProbeKeyIdx)
	if !ok || val == nil {
		if cfg.JoinType == "LEFT" && cfg.BuildRight {
			merged := mergeTuplesWithNullsAndArena(t, cfg.BuildColsCount, cfg.JoinColMap, arena)
			return onMatch(merged)
		}
		return nil
	}
	iKey, isInt := toInt64Fast(val)
	if !isInt {
		if cfg.JoinType == "LEFT" && cfg.BuildRight {
			merged := mergeTuplesWithNullsAndArena(t, cfg.BuildColsCount, cfg.JoinColMap, arena)
			return onMatch(merged)
		}
		return nil
	}

	found := false
	if cfg.IsFlatIntTable {
		slot := int(splitmix64(uint64(iKey)) & uint64(cfg.FlatIntMask))
		for cfg.FlatIntTable[slot].used {
			if cfg.FlatIntTable[slot].key == iKey {
				buildTuple := cfg.FlatIntTable[slot].tuple
				merged := mergeTuplesDirect(t, buildTuple, cfg.BuildRight, cfg.JoinColMap, arena)
				if cfg.ParsedJoinFilter == nil {
					found = true
					if err := onMatch(merged); err != nil {
						return err
					}
				} else {
					matched, evalErr := g.evalJoinFilter(merged, cfg.ParsedJoinFilter)
					if evalErr != nil {
						return evalErr
					}
					if matched {
						found = true
						if err := onMatch(merged); err != nil {
							return err
						}
					}
				}
			}
			slot = (slot + 1) & cfg.FlatIntMask
		}
	} else if len(cfg.IntHashTable) > 0 {
		if matches, exists := cfg.IntHashTable[iKey]; exists {
			for _, m := range matches {
				merged := mergeTuplesDirect(t, m.tuple, cfg.BuildRight, cfg.JoinColMap, arena)
				if cfg.ParsedJoinFilter == nil {
					found = true
					if err := onMatch(merged); err != nil {
						return err
					}
				} else {
					matched, evalErr := g.evalJoinFilter(merged, cfg.ParsedJoinFilter)
					if evalErr != nil {
						return evalErr
					}
					if matched {
						found = true
						if err := onMatch(merged); err != nil {
							return err
						}
					}
				}
			}
		}
	}

	if !found && cfg.JoinType == "LEFT" && cfg.BuildRight {
		merged := mergeTuplesWithNullsAndArena(t, cfg.BuildColsCount, cfg.JoinColMap, arena)
		return onMatch(merged)
	}
	return nil
}

func (g *GatherIterator) evalJoinFilter(t Tuple, filter proc.Expr) (bool, error) {
	return EvalTupleBoolExprWithContextErr(t, filter, nil, g.sessionVars)
}

func mergeTuplesDirect(probeTuple, buildTuple Tuple, buildRight bool, colMap *ColumnIndexMap, arena *storage.Arena) Tuple {
	if probeTuple.Lazy != nil {
		probeTuple.Materialize()
	}
	if buildTuple.Lazy != nil {
		buildTuple.Materialize()
	}
	var leftVals, rightVals []any
	if buildRight {
		leftVals = probeTuple.Values
		rightVals = buildTuple.Values
	} else {
		leftVals = buildTuple.Values
		rightVals = probeTuple.Values
	}
	totalLen := len(leftVals) + len(rightVals)
	var vals []any
	if arena != nil {
		vals = arena.AllocAnySlice(totalLen)
	} else {
		vals = make([]any, totalLen)
	}
	copy(vals, leftVals)
	copy(vals[len(leftVals):], rightVals)
	return Tuple{
		Values: vals,
		Index:  colMap,
	}
}

type fastV2IntAggPlan struct {
	hasGroup    bool
	groupColIdx int
	groupSlot   int
	slotForCol  []int
	fieldSlots  []int
}

func buildFastV2IntAggPlan(schema *storage.TableSchema, tmpl *AggregateIterator) *fastV2IntAggPlan {
	if schema == nil || tmpl == nil || len(tmpl.groupKeys) > 1 || len(tmpl.fields) == 0 || len(tmpl.fields) > 16 {
		return nil
	}
	if tmpl.groupByMod != proc.GroupByNormal || len(tmpl.groupingSets) > 0 {
		return nil
	}
	colMap := make(map[int]int, 8)
	maxCol := -1
	addCol := func(cIdx int) (int, bool) {
		if cIdx < 0 || cIdx >= len(schema.Columns) {
			return -1, false
		}
		if schema.Columns[cIdx].Type != storage.TypeInt {
			return -1, false
		}
		if s, ok := colMap[cIdx]; ok {
			return s, true
		}
		if len(colMap) >= 16 {
			return -1, false
		}
		s := len(colMap)
		colMap[cIdx] = s
		if cIdx > maxCol {
			maxCol = cIdx
		}
		return s, true
	}

	plan := &fastV2IntAggPlan{
		groupColIdx: -1,
		groupSlot:   -1,
		fieldSlots:  make([]int, len(tmpl.fields)),
	}
	if len(tmpl.groupKeys) == 1 {
		if len(tmpl.groupKeyIdx) != 1 {
			return nil
		}
		gs, ok := addCol(tmpl.groupKeyIdx[0])
		if !ok {
			return nil
		}
		plan.hasGroup = true
		plan.groupColIdx = tmpl.groupKeyIdx[0]
		plan.groupSlot = gs
	}

	for i := range tmpl.fields {
		f := &tmpl.fields[i]
		plan.fieldSlots[i] = -1
		if f.isLiteral || f.isStar {
			continue
		}
		if f.isDistinct || !isSimpleParsedArg(f.parsed) || f.isInt32Sum {
			return nil
		}
		switch f.fnType {
		case aggCount, aggSum, aggTotal, aggAvg, aggMin, aggMax:
		default:
			return nil
		}
		fs, ok := addCol(f.argColIdx)
		if !ok {
			return nil
		}
		plan.fieldSlots[i] = fs
	}

	if maxCol < 0 {
		plan.slotForCol = nil
	} else {
		plan.slotForCol = make([]int, maxCol+1)
		for i := range plan.slotForCol {
			plan.slotForCol[i] = -1
		}
		for cIdx, slot := range colMap {
			plan.slotForCol[cIdx] = slot
		}
	}
	return plan
}

func (p *fastV2IntAggPlan) accumulate(tmpl *AggregateIterator, acc *groupAccumulator, vals []int64, nulls []bool) error {
	for fIdx := range tmpl.fields {
		f := &tmpl.fields[fIdx]
		if f.isLiteral || f.fnType == aggGrouping {
			continue
		}
		if f.isStar {
			acc.counts[fIdx]++
			continue
		}
		slot := p.fieldSlots[fIdx]
		if slot < 0 || nulls[slot] {
			continue
		}
		v := vals[slot]
		switch f.fnType {
		case aggCount:
			acc.counts[fIdx]++
		case aggSum, aggTotal, aggAvg:
			if !acc.intOverflowed[fIdx] && !acc.isDecimal[fIdx] {
				if acc.counts[fIdx] == 0 {
					acc.hasIntSum[fIdx] = true
				}
				if acc.hasIntSum[fIdx] {
					cur := acc.intSums[fIdx]
					if (v > 0 && cur > math.MaxInt64-v) || (v < 0 && cur < math.MinInt64-v) {
						if err := tmpl.addIntSum(acc, fIdx, v, f.fnType); err != nil {
							return err
						}
						continue
					}
					acc.intSums[fIdx] = cur + v
					acc.counts[fIdx]++
					continue
				}
			}
			if err := tmpl.addIntSum(acc, fIdx, v, f.fnType); err != nil {
				return err
			}
		case aggMin:
			acc.counts[fIdx]++
			if acc.mins[fIdx] == nil {
				acc.mins[fIdx] = v
			} else if cur, ok := acc.mins[fIdx].(int64); ok && v < cur {
				acc.mins[fIdx] = v
			}
		case aggMax:
			acc.counts[fIdx]++
			if acc.maxs[fIdx] == nil {
				acc.maxs[fIdx] = v
			} else if cur, ok := acc.maxs[fIdx].(int64); ok && v > cur {
				acc.maxs[fIdx] = v
			}
		}
	}
	return nil
}

func (g *GatherIterator) ColumnRawType(colName string) string {
	return lookupColumnRawType(g.schema, colName)
}
