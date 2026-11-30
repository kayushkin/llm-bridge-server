package people

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/ownership"
	peoplerecords "github.com/kayushkin/llm-bridge-server/internal/connectedrecords/people"
)

// InProcessDirectory is the people records of this server, called in Go, as
// one owner: every read is narrowed to that owner's people and every person
// made is theirs.
type InProcessDirectory struct {
	Store *peoplerecords.Store
	// OwnerPrincipalID is the principal whose chat accounts multichat holds
	// (messaging.owner_principal_id).
	OwnerPrincipalID string
	// Context is what each call runs under; nil is context.Background.
	Context context.Context
}

func (directory InProcessDirectory) context() context.Context {
	if directory.Context == nil {
		return context.Background()
	}
	return directory.Context
}

func (directory InProcessDirectory) scope() ownership.Scope {
	return ownership.OwnedBy(directory.OwnerPrincipalID)
}

// asDirectoryError gives a people records error the error this package's
// callers tell apart, keeping its words.
func asDirectoryError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, peoplerecords.ErrNotFound):
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	case errors.Is(err, peoplerecords.ErrInvalid):
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	case errors.Is(err, peoplerecords.ErrConflict):
		return fmt.Errorf("%w: %v", ErrConflict, err)
	}
	return fmt.Errorf("%w: %w", ErrPeopleStoreFailed, err)
}

func identityOf(identity peoplerecords.Identity) Identity {
	return Identity{ID: identity.ID, PersonID: identity.PersonID, Kind: identity.Kind, Value: identity.Value, Label: identity.Label,
		LinkedBy: identity.LinkedBy, Reason: identity.Reason, LinkedAt: identity.LinkedAt}
}

func personOf(person peoplerecords.Person) Person {
	tags := person.Tags
	if tags == nil {
		tags = []string{}
	}
	return Person{ID: person.ID, DisplayName: person.DisplayName, Tags: tags, DeletedAt: person.DeletedAt}
}

func linkInputOf(link Link) peoplerecords.IdentityLinkInput {
	return peoplerecords.IdentityLinkInput{Kind: link.Kind, Value: link.Value, Label: link.Label, LinkedBy: link.LinkedBy, Reason: link.Reason, Move: link.Move}
}

func (directory InProcessDirectory) LinkSources() ([]string, error) {
	names := make([]string, len(peoplerecords.LinkSources))
	for index, source := range peoplerecords.LinkSources {
		names[index] = source.Source
	}
	return names, nil
}

func (directory InProcessDirectory) OwnerOf(userID string) (*Identity, error) {
	resolution, err := directory.Store.ResolveIdentity(directory.context(), directory.scope(), IdentityKindMatrixUser, userID)
	if errors.Is(err, peoplerecords.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, asDirectoryError(err)
	}
	identity := identityOf(resolution.Identity)
	return &identity, nil
}

func (directory InProcessDirectory) MatrixUserIdentities() (map[string]Identity, error) {
	const pageSize = 1000
	identities := map[string]Identity{}
	for offset := 0; ; offset += pageSize {
		page, err := directory.Store.ListIdentities(directory.context(), directory.scope(), peoplerecords.IdentityFilter{Kind: IdentityKindMatrixUser, Limit: pageSize, Offset: offset})
		if err != nil {
			return nil, asDirectoryError(err)
		}
		for _, identity := range page {
			identities[identity.Value] = identityOf(identity)
		}
		if len(page) < pageSize {
			return identities, nil
		}
	}
}

func (directory InProcessDirectory) Person(id string) (Person, error) {
	detail, err := directory.Store.GetPerson(directory.context(), directory.scope(), id)
	if err != nil {
		return Person{}, asDirectoryError(err)
	}
	return personOf(detail.Person), nil
}

func (directory InProcessDirectory) Persons() (map[string]Person, error) {
	const pageSize = 1000
	persons := map[string]Person{}
	for offset := 0; ; offset += pageSize {
		page, err := directory.Store.ListPersons(directory.context(), directory.scope(), peoplerecords.PersonFilter{IncludeDeleted: true, Limit: pageSize, Offset: offset})
		if err != nil {
			return nil, asDirectoryError(err)
		}
		for _, person := range page {
			persons[person.ID] = personOf(person)
		}
		if len(page) < pageSize {
			return persons, nil
		}
	}
}

func (directory InProcessDirectory) CreatePerson(displayName string, links []Link) (string, error) {
	if strings.TrimSpace(displayName) == "" {
		return "", errors.New("a new person needs a display name")
	}
	identities := make([]peoplerecords.IdentityLinkInput, len(links))
	for index, link := range links {
		identities[index] = linkInputOf(link)
	}
	created, err := directory.Store.CreatePerson(directory.context(), directory.OwnerPrincipalID, peoplerecords.PersonInput{DisplayName: displayName, Identities: identities})
	if err != nil {
		return "", asDirectoryError(err)
	}
	return created.ID, nil
}

func (directory InProcessDirectory) AddIdentity(personID string, link Link) (Identity, error) {
	identity, _, err := directory.Store.AddIdentity(directory.context(), directory.scope(), personID, linkInputOf(link))
	if err != nil {
		return Identity{}, asDirectoryError(err)
	}
	return identityOf(identity), nil
}

func (directory InProcessDirectory) RemoveIdentity(identityID string) error {
	return asDirectoryError(directory.Store.RemoveIdentity(directory.context(), directory.scope(), identityID))
}
