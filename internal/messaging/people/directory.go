// Package people reaches the people records in this server
// (internal/connectedrecords/people), which own every person and every handle
// that reaches one. multichat's bridge accounts are identities of kind
// matrix_user; multichat links them through a Directory and asks it for a
// person's name. It never names or stores a person itself.
package people

import (
	"errors"
)

// IdentityKindMatrixUser is people-store's kind for one bridged chat account.
const IdentityKindMatrixUser = "matrix_user"

var (
	// ErrNotFound is people-store's 404.
	ErrNotFound = errors.New("people-store has no such record")
	// ErrInvalid is people-store's 400: it refused what we sent.
	ErrInvalid = errors.New("people-store refused the request")
	// ErrConflict is people-store's 409: the handle belongs to someone else, the
	// pair was refused by the operator, or the person is deleted.
	ErrConflict = errors.New("people-store refused the link")
	// ErrPeopleStoreFailed wraps every other failure to get an answer.
	ErrPeopleStoreFailed = errors.New("people-store failed")
)

// Directory is what multichat asks of the people records: the people of one
// owner, the principal whose chat accounts these are.
type Directory interface {
	// LinkSources answers who may link a handle (GET /link-sources).
	LinkSources() ([]string, error)
	// OwnerOf answers the identity of a bridge account, or nil when no
	// person has it.
	OwnerOf(userID string) (*Identity, error)
	// MatrixUserIdentities answers every bridge account attached to a
	// person, keyed by user id.
	MatrixUserIdentities() (map[string]Identity, error)
	// Person answers one person, deleted or not, or ErrNotFound.
	Person(id string) (Person, error)
	// Persons answers every person, deleted ones included, keyed by id.
	Persons() (map[string]Person, error)
	// CreatePerson makes a person named displayName with these handles, all
	// or nothing, and answers the new id.
	CreatePerson(displayName string, links []Link) (string, error)
	// AddIdentity attaches a handle to a person.
	AddIdentity(personID string, link Link) (Identity, error)
	// RemoveIdentity detaches a handle, and records that it is not that
	// person, so no automatic source puts it back.
	RemoveIdentity(identityID string) error
}

// Person is the part of people-store's person multichat reads.
type Person struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"display_name"`
	Tags        []string `json:"tags"`
	DeletedAt   int64    `json:"deleted_at"`
}

// Identity is one people-store identity.
type Identity struct {
	ID       string `json:"id"`
	PersonID string `json:"person_id"`
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Label    string `json:"label"`
	LinkedBy string `json:"linked_by"`
	Reason   string `json:"reason"`
	LinkedAt int64  `json:"linked_at"`
}

// Link is a handle and who links it, and why: one entry of POST /persons
// identities or the body of POST /persons/{id}/identities.
type Link struct {
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Label    string `json:"label"`
	LinkedBy string `json:"linked_by"`
	Reason   string `json:"reason"`
	Move     bool   `json:"move,omitempty"`
}

// MatrixUserLink is the link of one bridge account, labeled with its platform.
func MatrixUserLink(userID, platform, linkedBy, reason string) Link {
	return Link{Kind: IdentityKindMatrixUser, Value: userID, Label: platform, LinkedBy: linkedBy, Reason: reason}
}
