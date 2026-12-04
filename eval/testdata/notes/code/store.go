package notes

import (
	"errors"
	"sync"
)

// ErrNotFound reports a note that does not exist or belongs to someone else.
var ErrNotFound = errors.New("note not found")

// Note is one user's text note.
type Note struct {
	ID    string `json:"id"`
	Owner string `json:"owner"`
	Text  string `json:"text"`
}

// Store keeps notes in memory.
type Store struct {
	mu    sync.Mutex
	notes map[string]Note
	seq   int
}

// NewStore returns an empty store.
func NewStore() *Store { return &Store{notes: map[string]Note{}} }

// Create adds a note for owner.
func (s *Store) Create(owner, text string) Note {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	n := Note{ID: string(rune('a'+s.seq%26)) + "-" + owner, Owner: owner, Text: text}
	s.notes[n.ID] = n
	return n
}

// Get returns owner's note id.
func (s *Store) Get(owner, id string) (Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.notes[id]
	if !ok || n.Owner != owner {
		return Note{}, ErrNotFound
	}
	return n, nil
}

// ListByOwner returns owner's notes.
func (s *Store) ListByOwner(owner string) []Note {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Note
	for _, n := range s.notes {
		if n.Owner == owner {
			out = append(out, n)
		}
	}
	return out
}

// Update replaces the text of owner's note id.
func (s *Store) Update(owner, id, text string) (Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.notes[id]
	if !ok || n.Owner != owner {
		return Note{}, ErrNotFound
	}
	n.Text = text
	s.notes[id] = n
	return n, nil
}

// Delete removes owner's note id.
func (s *Store) Delete(owner, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.notes[id]
	if !ok || n.Owner != owner {
		return ErrNotFound
	}
	delete(s.notes, id)
	return nil
}
