package shortnamer

import (
	"context"
	"errors"
	"fmt"

	"github.com/kayushkin/llm-bridge-server/internal/references/shortnames"
)

// InProcessStore is the short names module of this server, called in Go.
type InProcessStore struct {
	Store *shortnames.Store
}

func (store InProcessStore) Namespace(_ context.Context, name string) (Namespace, error) {
	namespace, err := store.Store.GetNamespace(name)
	if errors.Is(err, shortnames.ErrNotFound) {
		return Namespace{}, fmt.Errorf("%w: %s: %w", ErrNamespaceMissing, name, err)
	}
	if err != nil {
		return Namespace{}, fmt.Errorf("short names: namespace %s: %w", name, err)
	}
	return Namespace{Name: namespace.Name, ReservedSegments: namespace.ReservedSegments}, nil
}

func (store InProcessStore) AllShortNames(_ context.Context, namespace string) ([]ShortName, error) {
	const pageSize = 1000
	var all []ShortName
	for offset := 0; ; offset += pageSize {
		page, err := store.Store.ListShortNames(shortnames.ShortNameFilter{Namespace: namespace, IncludeSuperseded: true, Limit: pageSize, Offset: offset})
		if err != nil {
			return nil, fmt.Errorf("short names: listing %s: %w", namespace, err)
		}
		for _, name := range page {
			all = append(all, shortNameOf(name))
		}
		if len(page) < pageSize {
			return all, nil
		}
	}
}

func (store InProcessStore) CreateShortName(_ context.Context, name NewShortName) (ShortName, error) {
	created, _, err := store.Store.CreateShortName(shortnames.CreateShortNameRequest{Namespace: name.Namespace, Path: name.Path,
		EntityType: name.EntityType, EntityID: name.EntityID, CreatedBy: name.CreatedBy, Reason: name.Reason})
	if errors.Is(err, shortnames.ErrConflict) {
		return ShortName{}, fmt.Errorf("%w: %w", ErrPathTaken, err)
	}
	if err != nil {
		return ShortName{}, fmt.Errorf("short names: naming %s %s: %w", name.EntityType, name.EntityID, err)
	}
	return shortNameOf(created), nil
}

func shortNameOf(name shortnames.ShortName) ShortName {
	return ShortName{ID: name.ID, Namespace: name.Namespace, Path: name.Path, EntityType: name.EntityType, EntityID: name.EntityID,
		CreatedBy: name.CreatedBy, Reason: name.Reason, CreatedAt: name.CreatedAt, SupersededAt: name.SupersededAt, SupersededBy: name.SupersededBy}
}
