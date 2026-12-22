package engine

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/sqlutil"
)

func cleanSynonymIdent(raw string) string {
	trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), ";"))
	if trimmed == "" {
		return ""
	}
	parts := sqlutil.SplitTopLevel(trimmed, '.')
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		c := cleanIdentifier(p)
		if c != "" {
			cleaned = append(cleaned, c)
		}
	}
	return strings.Join(cleaned, ".")
}

func (s *Coordinator) resolveSynonymStorageKey(cs *ClientSession, cleanName string) string {
	if s == nil || cs == nil || cleanName == "" {
		return cleanName
	}
	if resolved := s.resolveStorageTableName(cs, cleanName); resolved != "" && resolved != cleanName {
		return resolved
	}
	return cleanName
}

func (s *Coordinator) lookupSynonym(cs *ClientSession, rawIdent string) (*catalog.SynonymDef, bool) {
	if s == nil || s.catalog == nil {
		return nil, false
	}
	clean := cleanSynonymIdent(rawIdent)
	if clean == "" {
		return nil, false
	}
	if cs != nil {
		if dbKey := s.resolveSynonymStorageKey(cs, clean); dbKey != clean {
			if syn, err := s.catalog.GetSynonym(dbKey); err == nil {
				return syn, true
			}
		}
	}
	if syn, err := s.catalog.GetSynonym(clean); err == nil {
		return syn, true
	}
	return nil, false
}

// resolveSynonymTarget resolves rawIdent 1-hop through registered synonyms, rejecting synonym chaining.
func (s *Coordinator) resolveSynonymTarget(cs *ClientSession, rawIdent string) (string, error) {
	syn, ok := s.lookupSynonym(cs, rawIdent)
	if !ok {
		return rawIdent, nil
	}
	if _, chained := s.lookupSynonym(cs, syn.BaseObjectName); chained {
		return "", fmt.Errorf("%w: %s -> %s", catalog.ErrSynonymChaining, syn.Name, syn.BaseObjectName)
	}
	return syn.BaseObjectName, nil
}

// execCreateSynonym parses and executes T-SQL CREATE SYNONYM [schema.]name FOR base_object_name.
func (s *Coordinator) execCreateSynonym(trimmed string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	rem, ok := sqlutil.TrimPrefixKeyword(trimmed, "CREATE SYNONYM")
	if !ok {
		return nil, fmt.Errorf("invalid CREATE SYNONYM statement")
	}
	rem = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rem), ";"))
	forIdx := sqlutil.FindTopLevelKeyword(rem, "FOR")
	if forIdx < 0 {
		return nil, fmt.Errorf("syntax error in CREATE SYNONYM: missing FOR clause")
	}

	rawSynName := strings.TrimSpace(rem[:forIdx])
	rawTarget := strings.TrimSpace(rem[forIdx+len("FOR"):])
	synName := cleanSynonymIdent(rawSynName)
	targetName := cleanSynonymIdent(rawTarget)
	if synName == "" || targetName == "" {
		return nil, fmt.Errorf("syntax error in CREATE SYNONYM: synonym name and target object are required")
	}

	var schemaName string
	if parts := sqlutil.SplitTopLevel(synName, '.'); len(parts) >= 2 {
		schemaName = parts[len(parts)-2]
	}

	storeKey := s.resolveSynonymStorageKey(cs, synName)
	syn := &catalog.SynonymDef{
		Name:           storeKey,
		BaseObjectName: targetName,
		SchemaName:     schemaName,
		CreatedAt:      time.Now(),
	}
	if err := s.catalog.CreateSynonym(syn); err != nil {
		return nil, err
	}
	if txCtx := s.getTxContext(cs); txCtx != nil {
		txCtx.AddRollbackAction(func() error {
			return s.catalog.DropSynonym(storeKey)
		})
	}

	return &QueryResult{
		Success:    true,
		Command:    "CREATE SYNONYM",
		DurationUS: time.Since(start).Microseconds(),
	}, nil
}

// execDropSynonym parses and executes T-SQL DROP SYNONYM [IF EXISTS] [schema.]name.
func (s *Coordinator) execDropSynonym(trimmed string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	rem, ok := sqlutil.TrimPrefixKeyword(trimmed, "DROP SYNONYM")
	if !ok {
		return nil, fmt.Errorf("invalid DROP SYNONYM statement")
	}
	rem = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rem), ";"))

	ifExists := false
	if afterIf, ok := sqlutil.TrimPrefixKeyword(rem, "IF EXISTS"); ok {
		ifExists = true
		rem = strings.TrimSpace(afterIf)
	}

	synName := cleanSynonymIdent(rem)
	if synName == "" {
		return nil, fmt.Errorf("missing synonym name in DROP SYNONYM")
	}

	var prevSyn *catalog.SynonymDef
	dropKey := s.resolveSynonymStorageKey(cs, synName)
	if cur, gErr := s.catalog.GetSynonym(dropKey); gErr == nil && cur != nil {
		cp := *cur
		prevSyn = &cp
	}
	err := s.catalog.DropSynonym(dropKey)
	if err != nil && errors.Is(err, catalog.ErrSynonymNotFound) && cs != nil {
		if cur, gErr := s.catalog.GetSynonym(synName); gErr == nil && cur != nil {
			cp := *cur
			prevSyn = &cp
		}
		err = s.catalog.DropSynonym(synName)
	}
	if err != nil {
		if ifExists && errors.Is(err, catalog.ErrSynonymNotFound) {
			return &QueryResult{
				Success:    true,
				Command:    "DROP SYNONYM",
				DurationUS: time.Since(start).Microseconds(),
			}, nil
		}
		return nil, err
	}
	if prevSyn != nil {
		if txCtx := s.getTxContext(cs); txCtx != nil {
			txCtx.AddRollbackAction(func() error {
				return s.catalog.CreateSynonym(prevSyn)
			})
		}
	}

	return &QueryResult{
		Success:    true,
		Command:    "DROP SYNONYM",
		DurationUS: time.Since(start).Microseconds(),
	}, nil
}
