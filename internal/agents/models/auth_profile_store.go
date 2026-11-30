package models

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// AuthProfilesFile is the on-disk format for auth-profiles.json.
type AuthProfilesFile struct {
	Version               int                               `json:"version"`
	Profiles              map[string]*AuthProfileCredential `json:"profiles"`
	LastGood              map[string]string                 `json:"lastGood,omitempty"`
	AuthProfileUsageStats map[string]*AuthProfileUsageStats `json:"usageStats,omitempty"`
}

// AuthProfileUsageStats tracks per-profile usage.
type AuthProfileUsageStats struct {
	LastUsed      int64 `json:"lastUsed,omitempty"`
	ErrorCount    int   `json:"errorCount,omitempty"`
	LastFailureAt int64 `json:"lastFailureAt,omitempty"`
}

// AuthProfileStore manages reading/writing auth profiles.
type AuthProfileStore struct {
	mu   sync.Mutex
	path string
	data *AuthProfilesFile
}

// DefaultAuthProfileStore loads from the default OpenClaw auth-profiles.json path.
func DefaultAuthProfileStore() *AuthProfileStore {
	home, err := os.UserHomeDir()
	if err != nil {
		return &AuthProfileStore{path: "", data: &AuthProfilesFile{Version: 1, Profiles: make(map[string]*AuthProfileCredential)}}
	}
	p := filepath.Join(home, ".openclaw", "agents", "main", "agent", "auth-profiles.json")
	s, _ := NewAuthProfileStore(p)
	return s
}

// NewAuthProfileStore loads auth profiles from the given path.
func NewAuthProfileStore(path string) (*AuthProfileStore, error) {
	s := &AuthProfileStore{
		path: path,
		data: &AuthProfilesFile{Version: 1, Profiles: make(map[string]*AuthProfileCredential)},
	}
	if err := s.load(); err != nil && !os.IsNotExist(err) {
		return s, err
	}
	return s, nil
}

// Path returns the store file path.
func (s *AuthProfileStore) Path() string { return s.path }

// Profiles returns all profiles (not a copy — do not modify without lock).
func (s *AuthProfileStore) Profiles() map[string]*AuthProfileCredential {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Profiles
}

// SetProfile adds or updates a profile and saves.
func (s *AuthProfileStore) SetProfile(name string, cred *AuthProfileCredential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Profiles == nil {
		s.data.Profiles = make(map[string]*AuthProfileCredential)
	}
	s.data.Profiles[name] = cred
	return s.save()
}

// DeleteProfile removes a profile and saves.
func (s *AuthProfileStore) DeleteProfile(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Profiles == nil {
		return nil
	}
	delete(s.data.Profiles, name)
	return s.save()
}

// ProfilesForProvider returns all credentials for a given provider, sorted by priority.
func (s *AuthProfileStore) ProfilesForProvider(provider string) []*AuthProfileCredential {
	s.mu.Lock()
	defer s.mu.Unlock()

	var oauth, tokens, apiKeys []*AuthProfileCredential
	for _, c := range s.data.Profiles {
		if c.Provider != provider {
			continue
		}
		switch c.Type {
		case "oauth":
			oauth = append(oauth, c)
		case "token":
			tokens = append(tokens, c)
		case "api_key":
			apiKeys = append(apiKeys, c)
		}
	}
	result := make([]*AuthProfileCredential, 0, len(oauth)+len(tokens)+len(apiKeys))
	result = append(result, oauth...)
	result = append(result, tokens...)
	result = append(result, apiKeys...)
	return result
}

func (s *AuthProfileStore) load() error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, s.data)
}

func (s *AuthProfileStore) save() error {
	data, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0600)
}

// Reload re-reads the store from disk.
func (s *AuthProfileStore) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

// UpdateProfile updates a profile in-place and saves. Thread-safe.
func (s *AuthProfileStore) UpdateProfile(name string, cred *AuthProfileCredential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Profiles[name] = cred
	return s.save()
}

// FindProfileName returns the profile name for a credential pointer.
func (s *AuthProfileStore) FindProfileName(cred *AuthProfileCredential) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, c := range s.data.Profiles {
		if c == cred {
			return name
		}
	}
	return fmt.Sprintf("%s:unknown", cred.Provider)
}
