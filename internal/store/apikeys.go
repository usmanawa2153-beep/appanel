package store

import "time"

// APIKey lets a script or the CLI call the panel API. Only a hash of the key
// is kept; the key itself is shown once, when it is created.
type APIKey struct {
	ID        int64     `json:"id"`
	OwnerID   int64     `json:"owner_id"`
	Name      string    `json:"name"`
	Prefix    string    `json:"prefix"` // first characters, to recognise the key in a list
	Hash      string    `json:"hash"`
	Scope     string    `json:"scope"` // "full" or "read"
	CreatedAt time.Time `json:"created_at"`
	LastUsed  time.Time `json:"last_used,omitempty"`
}

// ListAPIKeys returns all keys.
func (s *Store) ListAPIKeys() []APIKey {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]APIKey(nil), s.d.APIKeys...)
}

// CreateAPIKey saves a new key.
func (s *Store) CreateAPIKey(k APIKey) (APIKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k.ID = s.d.NextID
	s.d.NextID++
	if k.CreatedAt.IsZero() {
		k.CreatedAt = time.Now().UTC()
	}
	s.d.APIKeys = append(s.d.APIKeys, k)
	if err := s.save(); err != nil {
		s.d.APIKeys = s.d.APIKeys[:len(s.d.APIKeys)-1]
		s.d.NextID--
		return APIKey{}, err
	}
	return k, nil
}

// APIKeyByHash finds the key with this hash.
func (s *Store) APIKeyByHash(hash string) (APIKey, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, k := range s.d.APIKeys {
		if k.Hash == hash {
			return k, true
		}
	}
	return APIKey{}, false
}

// DeleteAPIKey revokes a key.
func (s *Store) DeleteAPIKey(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, k := range s.d.APIKeys {
		if k.ID == id {
			old := append([]APIKey(nil), s.d.APIKeys...)
			s.d.APIKeys = append(s.d.APIKeys[:i], s.d.APIKeys[i+1:]...)
			if err := s.save(); err != nil {
				s.d.APIKeys = old
				return err
			}
			return nil
		}
	}
	return ErrNotFound
}

// TouchAPIKey records a use, saving at most once a minute so reads stay cheap.
func (s *Store) TouchAPIKey(id int64, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.d.APIKeys {
		if s.d.APIKeys[i].ID == id {
			if now.Sub(s.d.APIKeys[i].LastUsed) > time.Minute {
				s.d.APIKeys[i].LastUsed = now.UTC()
				_ = s.save()
			}
			return
		}
	}
}
