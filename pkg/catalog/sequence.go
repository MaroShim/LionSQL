package catalog

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/storage"
)

var (
	ErrSequenceExists    = storage.NewClassSentinel(storage.ErrObjectAlreadyExists, "sequence already exists")
	ErrSequenceNotFound  = errors.New("sequence not found")
	ErrSequenceExhausted = errors.New("sequence exceeded maximum value")
)

// SequenceDef represents a persistent sequence object.
type SequenceDef struct {
	Name      string    `json:"name"`
	StartWith int64     `json:"start_with"`
	Increment int64     `json:"increment"`
	MinValue  int64     `json:"min_value"`
	MaxValue  int64     `json:"max_value"`
	Cycle     bool      `json:"cycle"`
	Current   int64     `json:"current"`
	HasNext   bool      `json:"has_next"` // true once NEXTVAL / NEXT VALUE FOR has been called
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	mu sync.Mutex `json:"-"`
}

// Next advances the sequence and returns the next value atomically.
func (s *SequenceDef) Next() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.HasNext {
		s.HasNext = true
		s.Current = s.StartWith
		s.UpdatedAt = time.Now()
		return s.Current, nil
	}
	if s.Increment == 0 {
		return 0, fmt.Errorf("sequence %q has zero increment", s.Name)
	}

	// Check overflow/bounds using unsigned distance to prevent signed int64 overflow/underflow.
	var nextVal int64
	if s.Increment > 0 {
		if s.Current >= s.MaxValue || uint64(s.MaxValue)-uint64(s.Current) < uint64(s.Increment) {
			if s.Cycle {
				nextVal = s.MinValue
			} else {
				return 0, fmt.Errorf("%w: sequence %q reached maximum value %d", ErrSequenceExhausted, s.Name, s.MaxValue)
			}
		} else {
			nextVal = s.Current + s.Increment
		}
	} else if s.Increment < 0 {
		if s.Current <= s.MinValue || uint64(s.Current)-uint64(s.MinValue) < uint64(0)-uint64(s.Increment) {
			if s.Cycle {
				nextVal = s.MaxValue
			} else {
				return 0, fmt.Errorf("%w: sequence %q reached minimum value %d", ErrSequenceExhausted, s.Name, s.MinValue)
			}
		} else {
			nextVal = s.Current + s.Increment
		}
	}

	s.Current = nextVal
	s.UpdatedAt = time.Now()
	return s.Current, nil
}

// Restart resets the current value of the sequence to a new restart value.
func (s *SequenceDef) Restart(val int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if val < s.MinValue || val > s.MaxValue {
		return fmt.Errorf("restart value %d is out of bounds [%d, %d]", val, s.MinValue, s.MaxValue)
	}
	s.Current = val
	s.StartWith = val
	s.HasNext = false
	s.UpdatedAt = time.Now()
	return nil
}

// SetVal sets the current value and advance status of the sequence (PostgreSQL setval semantics).
// If isCalled is true, the next call to Next() advances the sequence first.
// If isCalled is false, the next call to Next() returns val without advancing.
func (s *SequenceDef) SetVal(val int64, isCalled bool) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if val < s.MinValue || val > s.MaxValue {
		return 0, fmt.Errorf("setval value %d is out of bounds [%d, %d]", val, s.MinValue, s.MaxValue)
	}
	s.Current = val
	s.HasNext = isCalled
	if !isCalled {
		s.StartWith = val
	}
	s.UpdatedAt = time.Now()
	return val, nil
}

// Snapshot returns a race-free copy of the sequence definition.
func (s *SequenceDef) Snapshot() *SequenceDef {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &SequenceDef{
		Name:      s.Name,
		StartWith: s.StartWith,
		Increment: s.Increment,
		MinValue:  s.MinValue,
		MaxValue:  s.MaxValue,
		Cycle:     s.Cycle,
		Current:   s.Current,
		HasNext:   s.HasNext,
		CreatedAt: s.CreatedAt,
		UpdatedAt: s.UpdatedAt,
	}
}

// CurrentVal returns the current value of the sequence.
func (s *SequenceDef) CurrentVal() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Current
}

// RegisterSequence registers a sequence definition in the catalog.
// Returns ErrSequenceExists if a sequence with the same name already exists.
func (c *Catalog) RegisterSequence(seq *SequenceDef) error {
	if seq == nil || seq.Name == "" {
		return errors.New("invalid sequence definition")
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(seq.Name)
	if c.sequences == nil {
		c.sequences = make(map[string]*SequenceDef)
	}
	if _, exists := c.sequences[key]; exists {
		return storage.ClassErrorf(storage.ErrObjectAlreadyExists, "%w: relation %q already exists", ErrSequenceExists, seq.Name)
	}
	c.sequences[key] = seq
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			delete(c.sequences, key)
			return err
		}
	}
	return nil
}

// GetSequence retrieves a sequence definition by name.
func (c *Catalog) GetSequence(name string) (*SequenceDef, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.sequences == nil {
		return nil, fmt.Errorf("%w: %s", ErrSequenceNotFound, name)
	}
	key := strings.ToLower(name)
	seq, exists := c.sequences[key]
	if !exists || seq == nil {
		return nil, fmt.Errorf("%w: %s", ErrSequenceNotFound, name)
	}
	return seq, nil
}

// DropSequence removes a sequence from the catalog.
func (c *Catalog) DropSequence(name string, ifExists bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.sequences == nil {
		if ifExists {
			return nil
		}
		return fmt.Errorf("%w: %s", ErrSequenceNotFound, name)
	}
	key := strings.ToLower(name)
	if _, exists := c.sequences[key]; !exists {
		if ifExists {
			return nil
		}
		return fmt.Errorf("%w: %s", ErrSequenceNotFound, name)
	}
	existing := c.sequences[key]
	delete(c.sequences, key)
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			c.sequences[key] = existing
			return err
		}
	}
	return nil
}

// AlterSequence atomically mutates a registered sequence under catalog and sequence locks
// and persists the updated catalog metadata if persistence is enabled.
func (c *Catalog) AlterSequence(name string, fn func(s *SequenceDef) error) error {
	key := strings.ToLower(name)
	c.mu.Lock()
	defer c.mu.Unlock()

	seq, ok := c.sequences[key]
	if !ok || seq == nil {
		return fmt.Errorf("%w: %s", ErrSequenceNotFound, name)
	}
	seq.mu.Lock()
	prev := SequenceDef{
		Name:      seq.Name,
		StartWith: seq.StartWith,
		Increment: seq.Increment,
		MinValue:  seq.MinValue,
		MaxValue:  seq.MaxValue,
		Cycle:     seq.Cycle,
		Current:   seq.Current,
		HasNext:   seq.HasNext,
		CreatedAt: seq.CreatedAt,
		UpdatedAt: seq.UpdatedAt,
	}
	if err := fn(seq); err != nil {
		seq.StartWith = prev.StartWith
		seq.Increment = prev.Increment
		seq.MinValue = prev.MinValue
		seq.MaxValue = prev.MaxValue
		seq.Cycle = prev.Cycle
		seq.Current = prev.Current
		seq.HasNext = prev.HasNext
		seq.UpdatedAt = prev.UpdatedAt
		seq.mu.Unlock()
		return err
	}
	seq.UpdatedAt = time.Now()
	seq.mu.Unlock()

	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			seq.mu.Lock()
			seq.StartWith = prev.StartWith
			seq.Increment = prev.Increment
			seq.MinValue = prev.MinValue
			seq.MaxValue = prev.MaxValue
			seq.Cycle = prev.Cycle
			seq.Current = prev.Current
			seq.HasNext = prev.HasNext
			seq.UpdatedAt = prev.UpdatedAt
			seq.mu.Unlock()
			return err
		}
	}
	return nil
}

// ListSequences returns all registered sequences.
func (c *Catalog) ListSequences() []*SequenceDef {
	c.mu.RLock()
	defer c.mu.RUnlock()

	result := make([]*SequenceDef, 0, len(c.sequences))
	for _, s := range c.sequences {
		result = append(result, s)
	}
	return result
}
