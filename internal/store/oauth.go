package store

import (
	"time"
)

// OAuthClient is an AI app (Claude, Cursor, …) that registered itself so a
// person can connect it to the panel.
type OAuthClient struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	RedirectURIs []string  `json:"redirect_uris"`
	CreatedAt    time.Time `json:"created_at"`
}

// OAuthGrant is one person's connection of one app. Only hashes of the tokens
// are kept. Disconnecting deletes the grant, which ends both tokens at once.
type OAuthGrant struct {
	ID          int64     `json:"id"`
	UserID      int64     `json:"user_id"`
	ClientID    string    `json:"client_id"`
	ClientName  string    `json:"client_name"`
	Scope       string    `json:"scope"` // "full" or "read"
	AccessHash  string    `json:"access_hash"`
	AccessExp   time.Time `json:"access_exp"`
	RefreshHash string    `json:"refresh_hash"`
	RefreshExp  time.Time `json:"refresh_exp"`
	CreatedAt   time.Time `json:"created_at"`
	LastUsed    time.Time `json:"last_used,omitempty"`
}

const maxOAuthClients = 200

// AddOAuthClient saves a newly registered app, dropping stale registrations
// that nobody ever connected so open registration cannot fill the file.
func (s *Store) AddOAuthClient(c OAuthClient) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	used := map[string]bool{}
	for _, g := range s.d.OAuthGrants {
		used[g.ClientID] = true
	}
	old := s.d.OAuthClients
	keep := make([]OAuthClient, 0, len(old)+1)
	for _, x := range old {
		if used[x.ID] || time.Since(x.CreatedAt) < 24*time.Hour {
			keep = append(keep, x)
		}
	}
	if len(keep) >= maxOAuthClients {
		return ErrExists
	}
	s.d.OAuthClients = append(keep, c)
	if err := s.save(); err != nil {
		s.d.OAuthClients = old
		return err
	}
	return nil
}

// OAuthClientByID finds a registered app.
func (s *Store) OAuthClientByID(id string) (OAuthClient, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.d.OAuthClients {
		if c.ID == id {
			return c, true
		}
	}
	return OAuthClient{}, false
}

// CreateOAuthGrant stores a new connection.
func (s *Store) CreateOAuthGrant(g OAuthGrant) (OAuthGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g.ID = s.d.NextID
	s.d.NextID++
	if g.CreatedAt.IsZero() {
		g.CreatedAt = time.Now().UTC()
	}
	s.d.OAuthGrants = append(s.d.OAuthGrants, g)
	if err := s.save(); err != nil {
		s.d.OAuthGrants = s.d.OAuthGrants[:len(s.d.OAuthGrants)-1]
		s.d.NextID--
		return OAuthGrant{}, err
	}
	return g, nil
}

// OAuthGrantByAccess finds the grant that issued this access token.
func (s *Store) OAuthGrantByAccess(hash string) (OAuthGrant, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, g := range s.d.OAuthGrants {
		if g.AccessHash == hash {
			return g, true
		}
	}
	return OAuthGrant{}, false
}

// OAuthGrantByRefresh finds the grant that issued this refresh token.
func (s *Store) OAuthGrantByRefresh(hash string) (OAuthGrant, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, g := range s.d.OAuthGrants {
		if g.RefreshHash == hash {
			return g, true
		}
	}
	return OAuthGrant{}, false
}

// UpdateOAuthGrant replaces a grant (used to rotate tokens).
func (s *Store) UpdateOAuthGrant(g OAuthGrant) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.d.OAuthGrants {
		if s.d.OAuthGrants[i].ID == g.ID {
			old := s.d.OAuthGrants[i]
			s.d.OAuthGrants[i] = g
			if err := s.save(); err != nil {
				s.d.OAuthGrants[i] = old
				return err
			}
			return nil
		}
	}
	return ErrNotFound
}

// ListOAuthGrants returns one person's connections.
func (s *Store) ListOAuthGrants(userID int64) []OAuthGrant {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []OAuthGrant
	for _, g := range s.d.OAuthGrants {
		if g.UserID == userID {
			out = append(out, g)
		}
	}
	return out
}

// DeleteOAuthGrant disconnects an app. userID must own it.
func (s *Store) DeleteOAuthGrant(id, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, g := range s.d.OAuthGrants {
		if g.ID == id && g.UserID == userID {
			old := append([]OAuthGrant(nil), s.d.OAuthGrants...)
			s.d.OAuthGrants = append(s.d.OAuthGrants[:i], s.d.OAuthGrants[i+1:]...)
			if err := s.save(); err != nil {
				s.d.OAuthGrants = old
				return err
			}
			return nil
		}
	}
	return ErrNotFound
}

// TouchOAuthGrant records a use, saving at most once a minute.
func (s *Store) TouchOAuthGrant(id int64, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.d.OAuthGrants {
		if s.d.OAuthGrants[i].ID == id {
			if now.Sub(s.d.OAuthGrants[i].LastUsed) > time.Minute {
				s.d.OAuthGrants[i].LastUsed = now.UTC()
				_ = s.save()
			}
			return
		}
	}
}
