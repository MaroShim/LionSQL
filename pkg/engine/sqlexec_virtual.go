package engine

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/catalog/virtual"
	"lionsql/pkg/planner"
	"lionsql/pkg/storage"
)

var _ virtual.Source = (*Coordinator)(nil)

// ListTables satisfies virtual.Source.
func (s *Coordinator) ListTables() ([]*storage.TableSchema, error) {
	if s.engine == nil {
		return nil, nil
	}
	return s.engine.ListTables()
}

// GetTable satisfies virtual.Source.
func (s *Coordinator) GetTable(name string) (*storage.TableSchema, error) {
	if s.engine == nil {
		return nil, storage.ErrTableNotFound
	}
	return s.engine.GetTable(name)
}

// ListProcedures satisfies virtual.Source.
func (s *Coordinator) ListProcedures() []*catalog.Procedure {
	if s.catalog == nil {
		return nil
	}
	return s.catalog.ListProcedures()
}

// ListFunctions satisfies virtual.Source.
func (s *Coordinator) ListFunctions() []*catalog.Function {
	if s.catalog == nil {
		return nil
	}
	return s.catalog.ListFunctions()
}

// ListViews satisfies virtual.Source.
func (s *Coordinator) ListViews() []*catalog.View {
	if s.catalog == nil {
		return nil
	}
	return s.catalog.ListViews()
}

// ListSequences satisfies virtual.Source.
func (s *Coordinator) ListSequences() []*catalog.SequenceDef {
	if s.catalog == nil {
		return nil
	}
	return s.catalog.ListSequences()
}

// ListSynonyms satisfies virtual.Source.
func (s *Coordinator) ListSynonyms() []*catalog.SynonymDef {
	if s.catalog == nil {
		return nil
	}
	return s.catalog.ListSynonyms()
}

// GetView satisfies virtual.Source.
func (s *Coordinator) GetView(name string) (*catalog.View, error) {
	if s.catalog == nil {
		return nil, catalog.ErrViewNotFound
	}
	return s.catalog.GetView(name)
}

// GetSortedTables satisfies virtual.Source.
func (s *Coordinator) GetSortedTables() []*storage.TableSchema {
	if s.engine == nil {
		return nil
	}
	tables, _ := s.engine.ListTables()
	sort.Slice(tables, func(i, j int) bool {
		return tables[i].Name < tables[j].Name
	})
	return tables
}

// GetTableIndex returns the sorted catalog index of name for stable OID computation.
func (s *Coordinator) GetTableIndex(name string) (int, bool) {
	for i, t := range s.GetSortedTables() {
		if strings.EqualFold(t.Name, name) {
			return i, true
		}
	}
	return 0, false
}

// GetSortedViews satisfies virtual.Source.
func (s *Coordinator) GetSortedViews() []*catalog.View {
	if s.catalog == nil {
		return nil
	}
	views := s.catalog.ListViews()
	sort.Slice(views, func(i, j int) bool {
		return views[i].Name < views[j].Name
	})
	return views
}

// GetSortedProcedures satisfies virtual.Source.
func (s *Coordinator) GetSortedProcedures() []*catalog.Procedure {
	if s.catalog == nil {
		return nil
	}
	procs := s.catalog.ListProcedures()
	sort.Slice(procs, func(i, j int) bool {
		return procs[i].Name < procs[j].Name
	})
	return procs
}

func (s *Coordinator) getSortedTables() []*storage.TableSchema {
	return s.GetSortedTables()
}

func (s *Coordinator) getSortedViews() []*catalog.View {
	return s.GetSortedViews()
}

func (s *Coordinator) getSortedProcedures() []*catalog.Procedure {
	return s.GetSortedProcedures()
}

// GetTableRowCount returns row count for a table, consulting stats first then counting.
func (s *Coordinator) GetTableRowCount(name string) int64 {
	if s.catalog != nil {
		if st, ok := s.catalog.GetTableStats(name); ok && st != nil && st.RowCount > 0 {
			return st.RowCount
		}
	}
	if s.engine != nil {
		if rcp, ok := s.engine.(interface{ TableRowCount(string) (int64, error) }); ok {
			if cnt, err := rcp.TableRowCount(name); err == nil {
				return cnt
			}
		}
	}
	return 0
}

// GetPartitions returns partitions for table if supported.
func (s *Coordinator) GetPartitions(tableName string) ([]storage.PartitionInfo, error) {
	if s.engine == nil {
		return nil, nil
	}
	return s.engine.GetPartitions(tableName)
}

// ListTableStats returns planner statistics if supported.
func (s *Coordinator) ListTableStats() map[string]*planner.TableStats {
	if s.catalog == nil {
		return nil
	}
	return s.catalog.ListTableStats()
}

type sessionSource struct {
	virtual.Source
	currDb string
	cs     *ClientSession
}

func (ss *sessionSource) ListTables() ([]*storage.TableSchema, error) {
	tables, err := ss.Source.ListTables()
	if err != nil {
		return tables, err
	}
	if coord, ok := ss.Source.(*Coordinator); ok {
		return coord.filterTablesForSession(tables, ss.cs), nil
	}
	if ss.cs == nil {
		return tables, nil
	}
	shadow := ss.cs.GetShadowCatalog()
	if shadow == nil {
		return tables, nil
	}
	filtered := make([]*storage.TableSchema, 0, len(tables))
	for _, t := range tables {
		if shadow.IsTableDropped(t.Name) {
			continue
		}
		filtered = append(filtered, t)
	}
	return filtered, nil
}

func (ss *sessionSource) GetSortedTables() []*storage.TableSchema {
	tables, _ := ss.ListTables()
	sort.Slice(tables, func(i, j int) bool {
		return tables[i].Name < tables[j].Name
	})
	return tables
}

func (ss *sessionSource) GetTableIndex(name string) (int, bool) {
	for i, t := range ss.GetSortedTables() {
		if strings.EqualFold(t.Name, name) {
			return i, true
		}
	}
	return 0, false
}

func (ss *sessionSource) GetTable(name string) (*storage.TableSchema, error) {
	if coord, ok := ss.Source.(*Coordinator); ok {
		t, err := coord.getTable(ss.cs, name)
		if err != nil {
			return nil, err
		}
		if disp := tableDisplayName(t); disp != "" && disp != t.Name {
			cp := *t
			cp.Name = disp
			return &cp, nil
		}
		return t, nil
	}
	if ss.cs != nil {
		if shadow := ss.cs.GetShadowCatalog(); shadow != nil && shadow.IsTableDropped(name) {
			return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, name)
		}
	}
	return ss.Source.GetTable(name)
}

func (ss *sessionSource) ListSessionCursors() []virtual.CursorInfo {
	if ss.cs == nil {
		return nil
	}
	ss.cs.Mu.Lock()
	defer ss.cs.Mu.Unlock()
	if len(ss.cs.Cursors) == 0 {
		return nil
	}
	out := make([]virtual.CursorInfo, 0, len(ss.cs.Cursors))
	for _, c := range ss.cs.Cursors {
		if c == nil || c.IsClosed {
			continue
		}
		out = append(out, virtual.CursorInfo{
			Name:         c.Name,
			Statement:    c.Query,
			IsHoldable:   c.WithHold,
			IsBinary:     c.Binary,
			IsScrollable: c.Scroll,
			CreationTime: c.DeclaredAt,
		})
	}
	return out
}

func (ss *sessionSource) GetCurrentDatabase() string {
	if ss.currDb != "" {
		return ss.currDb
	}
	return "master"
}

func (ss *sessionSource) GetTableRowCount(name string) int64 {
	if coord, ok := ss.Source.(*Coordinator); ok {
		return coord.GetTableRowCount(coord.resolveStorageTableName(ss.cs, name))
	}
	if cp, ok := ss.Source.(interface{ GetTableRowCount(string) int64 }); ok {
		return cp.GetTableRowCount(name)
	}
	return 0
}

func (ss *sessionSource) ListTableStats() map[string]*planner.TableStats {
	if sp, ok := ss.Source.(interface{ ListTableStats() map[string]*planner.TableStats }); ok {
		return sp.ListTableStats()
	}
	return nil
}

func (ss *sessionSource) GetPartitions(tableName string) ([]storage.PartitionInfo, error) {
	if coord, ok := ss.Source.(*Coordinator); ok {
		return coord.GetPartitions(coord.resolveStorageTableName(ss.cs, tableName))
	}
	if pp, ok := ss.Source.(interface{ GetPartitions(string) ([]storage.PartitionInfo, error) }); ok {
		return pp.GetPartitions(tableName)
	}
	return nil, nil
}

func (s *Coordinator) execVirtualCatalogJoinSelect(sql string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	defer cs.withoutSkipRowMaps()()
	currDb := "master"
	if cs != nil {
		cs.Mu.Lock()
		if cs.Database != "" {
			currDb = cs.Database
		}
		cs.Mu.Unlock()
	}
	src := &sessionSource{Source: s, currDb: currDb, cs: cs}
	res, err := virtual.Execute(src, sql)
	if err != nil {
		return nil, err
	}
	return &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      res.Columns,
		Rows:         res.Rows,
		RowsAffected: int64(len(res.Rows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}
