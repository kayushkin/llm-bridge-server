package items

import (
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/items/model"
)

// A caller that locked an item in its own transaction holds every update of
// the item back until that transaction ends, so the version it read is still
// the item's version when it writes.
func TestLockItemInTransactionHoldsUpdatesUntilTheTransactionEnds(t *testing.T) {
	store := newTestStore(t)
	item := mustCreate(t, store, "as the model read it")

	transaction, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer transaction.Rollback()
	locked, err := store.LockItemInTransaction(transaction, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !locked.UpdatedAt.Equal(item.UpdatedAt) || locked.Title != item.Title {
		t.Fatalf("the locked item: %+v, want %+v", locked, item)
	}

	title := "edited meanwhile"
	updated := make(chan error, 1)
	go func() {
		_, err := store.UpdateItem(item.ID, &model.UpdateItemRequest{Title: &title})
		updated <- err
	}()
	select {
	case err := <-updated:
		t.Fatalf("an update landed while the item was locked (error %v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := transaction.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-updated:
		if err != nil {
			t.Fatalf("the update after the lock was released: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the update never landed after the lock was released")
	}
	after, err := store.GetItem(item.ID)
	if err != nil || after.Title != title || !after.UpdatedAt.After(item.UpdatedAt) {
		t.Fatalf("the item after the update: %+v, %v", after, err)
	}
}

func TestLockItemInTransactionDoesNotFindADeletedOrMissingItem(t *testing.T) {
	store := newTestStore(t)
	item := mustCreate(t, store, "to be deleted")
	if err := store.DeleteItem(item.ID, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{item.ID, "no-such-item"} {
		transaction, err := store.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if locked, err := store.LockItemInTransaction(transaction, id); err == nil {
			t.Errorf("locked %q: %+v", id, locked)
		}
		transaction.Rollback()
	}
}
