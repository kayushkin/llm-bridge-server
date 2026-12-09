package shortnamer

import (
	"context"
	"errors"
)

// The short-name store's contract is internal/references/shortnames/CONTRACT.md.
// This file reads and writes only the parts the naming pass needs.

// EntityTypeMultichatRoom is the entity_type of a name that points at a
// Matrix room, whose id is the entity_id verbatim.
const EntityTypeMultichatRoom = "multichat_room"

// NamespaceMessages is the namespace of dash's /messages page.
const NamespaceMessages = "messages"

// CreatedBy is the created_by the pass writes on every name it chooses.
const CreatedBy = "multichat-short-namer"

var (
	// ErrPathTaken is short-name-store's 409: another record holds the path,
	// or its first segment is reserved.
	ErrPathTaken = errors.New("short-name-store refused the path")
	// ErrNamespaceMissing is short-name-store's 404 for the namespace.
	ErrNamespaceMissing = errors.New("short-name-store has no such namespace")
)

// Namespace is the part of short-name-store's namespace the pass reads.
type Namespace struct {
	Name             string   `json:"name"`
	ReservedSegments []string `json:"reserved_segments"`
}

// ShortName is one short-name-store name.
type ShortName struct {
	ID           string `json:"id"`
	Namespace    string `json:"namespace"`
	Path         string `json:"path"`
	EntityType   string `json:"entity_type"`
	EntityID     string `json:"entity_id"`
	CreatedBy    string `json:"created_by"`
	Reason       string `json:"reason"`
	CreatedAt    int64  `json:"created_at"`
	SupersededAt int64  `json:"superseded_at"`
	SupersededBy string `json:"superseded_by"`
}

// Current reports whether no newer name has replaced this one.
func (name ShortName) Current() bool { return name.SupersededAt == 0 }

// NewShortName is the body of POST /short-names.
type NewShortName struct {
	Namespace  string `json:"namespace"`
	Path       string `json:"path"`
	EntityType string `json:"entity_type"`
	EntityID   string `json:"entity_id"`
	CreatedBy  string `json:"created_by"`
	Reason     string `json:"reason"`
}

// Store is what the pass asks of short-name-store.
type Store interface {
	Namespace(ctx context.Context, name string) (Namespace, error)
	// AllShortNames lists every name in the namespace, superseded ones and
	// every entity type included, reading every page.
	AllShortNames(ctx context.Context, namespace string) ([]ShortName, error)
	// CreateShortName writes one name. A 409 is ErrPathTaken.
	CreateShortName(ctx context.Context, name NewShortName) (ShortName, error)
}
