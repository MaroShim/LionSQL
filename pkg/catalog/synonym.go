package catalog

import (
	"errors"
	"sort"
	"strings"
	"time"

	"lionsql/pkg/storage"
)

var (
	ErrSynonymExists   = storage.NewClassSentinel(storage.ErrObjectAlreadyExists, "synonym already exists")
	ErrSynonymNotFound = errors.New("synonym not found")
	ErrSynonymChaining = errors.New("cannot chain synonyms (Msg 1775)")
)

// SynonymDef represents a persistent T-SQL synonym alias pointing to a base object.
type SynonymDef struct {
	Name           string    `json:"name"`
	BaseObjectName string    `json:"base_object_name"`
	SchemaName     string    `json:"schema_name,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

func normalizeSynonymKey(name string) string {
	clean := strings.ToLower(strings.TrimSpace(cleanCatalogIdent(name)))
	if strings.HasPrefix(clean, "dbo.") {
		return strings.TrimPrefix(clean, "dbo.")
	}
	if strings.HasPrefix(clean, "public.") {
		return strings.TrimPrefix(clean, "public.")
	}
	return clean
}

// CreateSynonym registers a new synonym in the catalog and persists catalog_objects.json.
func (c *Catalog) CreateSynonym(syn *SynonymDef) error {
	if syn == nil || strings.TrimSpace(syn.Name) == "" || strings.TrimSpace(syn.BaseObjectName) == "" {
		return errors.New("synonym name and base object name are required")
	}

	key := normalizeSynonymKey(syn.Name)
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.synonyms[key]; exists {
		return fmtSynonymExistsErr(syn.Name)
	}
	if syn.CreatedAt.IsZero() {
		syn.CreatedAt = time.Now()
	}
	c.synonyms[key] = syn
	if err := c.persistObjectsLocked(); err != nil {
		delete(c.synonyms, key)
		return err
	}
	return nil
}

func fmtSynonymExistsErr(name string) error {
	return errors.Join(ErrSynonymExists, errors.New("synonym "+name+" already exists"))
}

// DropSynonym removes a synonym from the catalog and persists catalog_objects.json.
func (c *Catalog) DropSynonym(name string) error {
	key := normalizeSynonymKey(name)
	c.mu.Lock()
	defer c.mu.Unlock()

	prev, exists := c.synonyms[key]
	if !exists {
		return ErrSynonymNotFound
	}
	delete(c.synonyms, key)
	if err := c.persistObjectsLocked(); err != nil {
		c.synonyms[key] = prev
		return err
	}
	return nil
}

// GetSynonym retrieves a synonym definition by name.
func (c *Catalog) GetSynonym(name string) (*SynonymDef, error) {
	key := normalizeSynonymKey(name)
	c.mu.RLock()
	defer c.mu.RUnlock()

	syn, exists := c.synonyms[key]
	if !exists {
		return nil, ErrSynonymNotFound
	}
	cp := *syn
	return &cp, nil
}

// ListSynonyms returns all registered synonyms sorted by name.
func (c *Catalog) ListSynonyms() []*SynonymDef {
	c.mu.RLock()
	defer c.mu.RUnlock()
	res := c.listSynonymsLocked()
	sort.Slice(res, func(i, j int) bool { return res[i].Name < res[j].Name })
	return res
}
