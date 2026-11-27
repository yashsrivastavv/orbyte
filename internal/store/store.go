// Package store persists durable session facts.
//
// Phase 0 ships a JSON-file implementation. Phase 1 replaces it with SQLite
// (WAL + change_log triggers) behind the same interface.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// ErrNotFound is returned when a session id is unknown.
var ErrNotFound = errors.New("session not found")

// Store is the persistence port. Update runs fn under the store's write lock,
// so read-modify-write of one session is atomic.
type Store interface {
	Create(ctx context.Context, s domain.Session) error
	Get(ctx context.Context, id domain.SessionID) (domain.Session, error)
	List(ctx context.Context) ([]domain.Session, error)
	Update(ctx context.Context, id domain.SessionID, fn func(*domain.Session) error) (domain.Session, error)
}

type fileData struct {
	Version  int                                 `json:"version"`
	Sessions map[domain.SessionID]domain.Session `json:"sessions"`
}

// FileStore keeps all sessions in one JSON file, rewritten atomically.
type FileStore struct {
	mu   sync.Mutex
	path string
	data fileData
}

// OpenFile loads (or creates) the store at path.
func OpenFile(path string) (*FileStore, error) {
	fs := &FileStore{path: path, data: fileData{Version: 1, Sessions: map[domain.SessionID]domain.Session{}}}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fs, nil
	case err != nil:
		return nil, fmt.Errorf("store: read %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, &fs.data); err != nil {
		return nil, fmt.Errorf("store: parse %s: %w", path, err)
	}
	if fs.data.Sessions == nil {
		fs.data.Sessions = map[domain.SessionID]domain.Session{}
	}
	return fs, nil
}

func (f *FileStore) flushLocked() error {
	raw, err := json.MarshalIndent(f.data, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.path), ".state-*.json")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), f.path)
}

func (f *FileStore) Create(_ context.Context, s domain.Session) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.data.Sessions[s.ID]; ok {
		return fmt.Errorf("store: session %s already exists", s.ID)
	}
	f.data.Sessions[s.ID] = s
	if err := f.flushLocked(); err != nil {
		delete(f.data.Sessions, s.ID)
		return err
	}
	return nil
}

func (f *FileStore) Get(_ context.Context, id domain.SessionID) (domain.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.data.Sessions[id]
	if !ok {
		return domain.Session{}, ErrNotFound
	}
	return s, nil
}

func (f *FileStore) List(_ context.Context) ([]domain.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Session, 0, len(f.data.Sessions))
	for _, s := range f.data.Sessions {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (f *FileStore) Update(_ context.Context, id domain.SessionID, fn func(*domain.Session) error) (domain.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.data.Sessions[id]
	if !ok {
		return domain.Session{}, ErrNotFound
	}
	next := old
	if err := fn(&next); err != nil {
		return old, err
	}
	f.data.Sessions[id] = next
	if err := f.flushLocked(); err != nil {
		f.data.Sessions[id] = old
		return old, err
	}
	return next, nil
}
