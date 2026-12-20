package auth

import "sync"

// lockedStore is a memory store safe for two goroutines.
type lockedStore struct {
	mu sync.Mutex
	m  memoryStore
}

func (s *lockedStore) Get(a string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.Get(a)
}

func (s *lockedStore) Set(a string, v []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.Set(a, v)
}

func (s *lockedStore) Delete(a string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.Delete(a)
}
