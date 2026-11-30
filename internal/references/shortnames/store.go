// Package shortnames owns the names a person types to reach a page:
// messages/kat, messages/20s30s/general. A name points at a record by the id
// the record's own store gave it, never by the record's name, and this store
// never reads the record. Two rules hold every write: a path, once given, is
// never handed to another record; and a record has one current name per
// namespace, its older names still resolving.
package shortnames

import (
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

var (
	// ErrNotFound is a 404.
	ErrNotFound = errors.New("not found")
	// ErrInvalid is a 400: the caller sent something this store refuses.
	ErrInvalid = errors.New("invalid")
	// ErrConflict is a 409: the write contradicts a row that exists.
	ErrConflict = errors.New("conflict")
)

// MaximumSegmentLength and MaximumSegments bound a path.
const (
	MaximumSegmentLength = 40
	MaximumSegments      = 3
	maximumEntityIDBytes = 512
)

var (
	segmentPattern    = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	entityTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// Store owns the module's records.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

//go:embed migrations/*.sql
var migrationFiles embed.FS

// ModuleSchema is the Postgres schema the names live in.
const ModuleSchema = "short_names"

// Module is the Postgres schema and role the names live in.
func Module() (postgresstorage.Module, error) {
	migrations, err := postgresstorage.MigrationsFromFiles(migrationFiles, "migrations")
	if err != nil {
		return postgresstorage.Module{}, err
	}
	return postgresstorage.Module{Schema: ModuleSchema, Role: "short_names_module", Migrations: migrations}, nil
}

// New keeps the names in db, the module's pool, provisioned and migrated.
func New(db *sql.DB) *Store {
	return &Store{db: db, now: time.Now}
}

// lockWrites makes every write to the names wait for the one before it, as
// the standalone store's immediate SQLite transactions did, so two writers
// cannot both find a path free and race to take it. It lasts until
// transaction ends.
func lockWrites(transaction *sql.Tx) error {
	_, err := transaction.Exec(`SELECT pg_advisory_xact_lock(hashtext('short_names.write'))`)
	return err
}

// CheckSegment says why a path segment is refused, or nil.
func CheckSegment(segment string) error {
	if len(segment) == 0 || len(segment) > MaximumSegmentLength {
		return fmt.Errorf("%w: segment %q must be 1–%d characters", ErrInvalid, segment, MaximumSegmentLength)
	}
	if !segmentPattern.MatchString(segment) {
		return fmt.Errorf("%w: segment %q must be lowercase ASCII letters and digits in words joined by single hyphens", ErrInvalid, segment)
	}
	return nil
}

// SplitPath checks a path and answers its segments.
func SplitPath(path string) ([]string, error) {
	if path == "" {
		return nil, fmt.Errorf("%w: path is required", ErrInvalid)
	}
	segments := strings.Split(path, "/")
	if len(segments) > MaximumSegments {
		return nil, fmt.Errorf("%w: path %q has %d segments; at most %d", ErrInvalid, path, len(segments), MaximumSegments)
	}
	for _, segment := range segments {
		if err := CheckSegment(segment); err != nil {
			return nil, fmt.Errorf("path %q: %w", path, err)
		}
	}
	return segments, nil
}

// Counts answers the health counts.
func (s *Store) Counts() (Counts, error) {
	var counts Counts
	err := s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM namespaces),
		(SELECT COUNT(*) FROM short_names),
		(SELECT COUNT(*) FROM short_names WHERE superseded_at = 0)`).Scan(&counts.Namespaces, &counts.ShortNames, &counts.CurrentShortNames)
	return counts, err
}

// ListNamespaces answers every namespace by name.
func (s *Store) ListNamespaces() ([]Namespace, error) {
	rows, err := s.db.Query(`SELECT name, description, reserved_segments, created_at, updated_at FROM namespaces ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	namespaces := []Namespace{}
	for rows.Next() {
		namespace, err := scanNamespace(rows)
		if err != nil {
			return nil, err
		}
		namespaces = append(namespaces, namespace)
	}
	return namespaces, rows.Err()
}

// GetNamespace answers one namespace.
func (s *Store) GetNamespace(name string) (Namespace, error) {
	return getNamespace(s.db, name)
}

type queryRower interface {
	QueryRow(query string, arguments ...any) *sql.Row
}

func getNamespace(database queryRower, name string) (Namespace, error) {
	namespace, err := scanNamespace(database.QueryRow(`SELECT name, description, reserved_segments, created_at, updated_at FROM namespaces WHERE name = $1`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return Namespace{}, fmt.Errorf("%w: no namespace %q", ErrNotFound, name)
	}
	return namespace, err
}

type scanner interface {
	Scan(destinations ...any) error
}

func scanNamespace(row scanner) (Namespace, error) {
	var namespace Namespace
	var reserved string
	if err := row.Scan(&namespace.Name, &namespace.Description, &reserved, &namespace.CreatedAt, &namespace.UpdatedAt); err != nil {
		return Namespace{}, err
	}
	if err := json.Unmarshal([]byte(reserved), &namespace.ReservedSegments); err != nil {
		return Namespace{}, fmt.Errorf("namespace %q: reserved_segments: %w", namespace.Name, err)
	}
	return namespace, nil
}

// PutNamespace creates a namespace or replaces its description and reserved
// segments, answering whether it was new. Reserving a segment a short name
// already starts with is a conflict naming those names.
func (s *Store) PutNamespace(name string, request PutNamespaceRequest) (Namespace, bool, error) {
	if err := CheckSegment(name); err != nil {
		return Namespace{}, false, fmt.Errorf("namespace name: %w", err)
	}
	reserved := map[string]bool{}
	for _, segment := range request.ReservedSegments {
		if err := CheckSegment(segment); err != nil {
			return Namespace{}, false, fmt.Errorf("reserved_segments: %w", err)
		}
		reserved[segment] = true
	}
	segments := make([]string, 0, len(reserved))
	for segment := range reserved {
		segments = append(segments, segment)
	}
	sort.Strings(segments)
	encoded, err := json.Marshal(segments)
	if err != nil {
		return Namespace{}, false, err
	}

	transaction, err := s.db.Begin()
	if err != nil {
		return Namespace{}, false, err
	}
	defer transaction.Rollback()
	if err := lockWrites(transaction); err != nil {
		return Namespace{}, false, err
	}
	if len(segments) > 0 {
		placeholders := make([]string, len(segments))
		arguments := []any{name}
		for index, segment := range segments {
			placeholders[index] = "$" + strconv.Itoa(index+2)
			arguments = append(arguments, segment)
		}
		rows, err := transaction.Query(`SELECT namespace || '/' || path FROM short_names WHERE namespace = $1 AND first_segment IN (`+strings.Join(placeholders, ", ")+`) ORDER BY path`, arguments...)
		if err != nil {
			return Namespace{}, false, err
		}
		var clashes []string
		for rows.Next() {
			var clash string
			if err := rows.Scan(&clash); err != nil {
				rows.Close()
				return Namespace{}, false, err
			}
			clashes = append(clashes, clash)
		}
		rows.Close()
		if len(clashes) > 0 {
			return Namespace{}, false, fmt.Errorf("%w: short names already start with a segment you want to reserve: %s", ErrConflict, strings.Join(clashes, ", "))
		}
	}
	now := s.now().Unix()
	result, err := transaction.Exec(`INSERT INTO namespaces (name, description, reserved_segments, created_at, updated_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (name) DO NOTHING`, name, strings.TrimSpace(request.Description), string(encoded), now, now)
	if err != nil {
		return Namespace{}, false, err
	}
	created, err := result.RowsAffected()
	if err != nil {
		return Namespace{}, false, err
	}
	if created == 0 {
		if _, err := transaction.Exec(`UPDATE namespaces SET description = $1, reserved_segments = $2, updated_at = $3 WHERE name = $4`,
			strings.TrimSpace(request.Description), string(encoded), now, name); err != nil {
			return Namespace{}, false, err
		}
	}
	namespace, err := getNamespace(transaction, name)
	if err != nil {
		return Namespace{}, false, err
	}
	return namespace, created == 1, transaction.Commit()
}

const shortNameColumns = `id, namespace, path, entity_type, entity_id, created_by, reason, created_at, superseded_at, superseded_by`

func scanShortName(row scanner) (ShortName, error) {
	var name ShortName
	err := row.Scan(&name.ID, &name.Namespace, &name.Path, &name.EntityType, &name.EntityID, &name.CreatedBy, &name.Reason, &name.CreatedAt, &name.SupersededAt, &name.SupersededBy)
	return name, err
}

func getShortNameBy(database queryRower, where string, arguments ...any) (ShortName, error) {
	name, err := scanShortName(database.QueryRow(`SELECT `+shortNameColumns+` FROM short_names WHERE `+where, arguments...))
	if errors.Is(err, sql.ErrNoRows) {
		return ShortName{}, ErrNotFound
	}
	return name, err
}

// GetShortName answers one short name by id.
func (s *Store) GetShortName(id string) (ShortName, error) {
	name, err := getShortNameBy(s.db, `id = $1`, id)
	if errors.Is(err, ErrNotFound) {
		return ShortName{}, fmt.Errorf("%w: no short name %q", ErrNotFound, id)
	}
	return name, err
}

// ShortNameFilter narrows ListShortNames.
type ShortNameFilter struct {
	Namespace         string
	EntityType        string
	EntityID          string
	IncludeSuperseded bool
	Limit             int
	Offset            int
}

// ListShortNames answers short names by namespace, then path.
func (s *Store) ListShortNames(filter ShortNameFilter) ([]ShortName, error) {
	if filter.EntityID != "" && filter.EntityType == "" {
		return nil, fmt.Errorf("%w: entity_id needs entity_type", ErrInvalid)
	}
	if filter.Limit == 0 {
		filter.Limit = 100
	}
	if filter.Limit < 1 || filter.Limit > 1000 {
		return nil, fmt.Errorf("%w: limit must be 1–1000", ErrInvalid)
	}
	if filter.Offset < 0 {
		return nil, fmt.Errorf("%w: offset must not be negative", ErrInvalid)
	}
	var conditions []string
	var arguments []any
	for _, condition := range []struct {
		column, value string
	}{{"namespace", filter.Namespace}, {"entity_type", filter.EntityType}, {"entity_id", filter.EntityID}} {
		if condition.value != "" {
			arguments = append(arguments, condition.value)
			conditions = append(conditions, condition.column+" = $"+strconv.Itoa(len(arguments)))
		}
	}
	if !filter.IncludeSuperseded {
		conditions = append(conditions, "superseded_at = 0")
	}
	query := `SELECT ` + shortNameColumns + ` FROM short_names`
	if len(conditions) > 0 {
		query += ` WHERE ` + strings.Join(conditions, " AND ")
	}
	query += ` ORDER BY namespace, path LIMIT $` + strconv.Itoa(len(arguments)+1) + ` OFFSET $` + strconv.Itoa(len(arguments)+2)
	arguments = append(arguments, filter.Limit, filter.Offset)
	rows, err := s.db.Query(query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []ShortName{}
	for rows.Next() {
		name, err := scanShortName(rows)
		if err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// Resolve answers the record a path names and that record's current name.
func (s *Store) Resolve(namespace, path string) (Resolution, error) {
	if namespace == "" || path == "" {
		return Resolution{}, fmt.Errorf("%w: namespace and path are both required", ErrInvalid)
	}
	name, err := getShortNameBy(s.db, `namespace = $1 AND path = $2`, namespace, path)
	if errors.Is(err, ErrNotFound) {
		return Resolution{}, fmt.Errorf("%w: nothing is called %s/%s", ErrNotFound, namespace, path)
	}
	if err != nil {
		return Resolution{}, err
	}
	if name.SupersededAt == 0 {
		return Resolution{ShortName: name, Current: name}, nil
	}
	current, err := getShortNameBy(s.db, `namespace = $1 AND entity_type = $2 AND entity_id = $3 AND superseded_at = 0`, name.Namespace, name.EntityType, name.EntityID)
	if err != nil {
		// Superseding always leaves a current name, so a missing one is a broken
		// database, not an answer.
		return Resolution{}, fmt.Errorf("%s/%s is superseded but %s %s has no current name: %w", namespace, path, name.EntityType, name.EntityID, err)
	}
	return Resolution{ShortName: name, Current: current}, nil
}

// CreateShortName gives a record a name and makes it the record's current one,
// answering whether the path was new. A path the record already holds becomes
// current again; a path another record holds, current or not, is a conflict.
func (s *Store) CreateShortName(request CreateShortNameRequest) (ShortName, bool, error) {
	request.CreatedBy = strings.TrimSpace(request.CreatedBy)
	request.Reason = strings.TrimSpace(request.Reason)
	switch {
	case request.Namespace == "":
		return ShortName{}, false, fmt.Errorf("%w: namespace is required", ErrInvalid)
	case !entityTypePattern.MatchString(request.EntityType):
		return ShortName{}, false, fmt.Errorf("%w: entity_type %q must be lowercase letters, digits and underscores, starting with a letter", ErrInvalid, request.EntityType)
	case request.EntityID == "" || len(request.EntityID) > maximumEntityIDBytes:
		return ShortName{}, false, fmt.Errorf("%w: entity_id is required and at most %d bytes", ErrInvalid, maximumEntityIDBytes)
	case request.CreatedBy == "":
		return ShortName{}, false, fmt.Errorf("%w: created_by is required", ErrInvalid)
	case request.Reason == "":
		return ShortName{}, false, fmt.Errorf("%w: reason is required", ErrInvalid)
	}
	segments, err := SplitPath(request.Path)
	if err != nil {
		return ShortName{}, false, err
	}

	transaction, err := s.db.Begin()
	if err != nil {
		return ShortName{}, false, err
	}
	defer transaction.Rollback()
	if err := lockWrites(transaction); err != nil {
		return ShortName{}, false, err
	}
	namespace, err := getNamespace(transaction, request.Namespace)
	if errors.Is(err, ErrNotFound) {
		return ShortName{}, false, fmt.Errorf("%w: no namespace %q", ErrInvalid, request.Namespace)
	}
	if err != nil {
		return ShortName{}, false, err
	}
	for _, reserved := range namespace.ReservedSegments {
		if segments[0] == reserved {
			return ShortName{}, false, fmt.Errorf("%w: %s/%s is a page of its own; a short name may not start with %q", ErrConflict, namespace.Name, reserved, reserved)
		}
	}

	now := s.now().Unix()
	holder, err := getShortNameBy(transaction, `namespace = $1 AND path = $2`, request.Namespace, request.Path)
	switch {
	case err == nil:
		if holder.EntityType != request.EntityType || holder.EntityID != request.EntityID {
			state := "current"
			if holder.SupersededAt != 0 {
				state = "superseded, and a path is never reused"
			}
			return ShortName{}, false, fmt.Errorf("%w: %s/%s already names %s %s (%s, %s)", ErrConflict, holder.Namespace, holder.Path, holder.EntityType, holder.EntityID, holder.ID, state)
		}
		if holder.SupersededAt == 0 {
			return holder, false, transaction.Commit()
		}
		if err := supersedeCurrent(transaction, request, holder.ID, now); err != nil {
			return ShortName{}, false, err
		}
		if _, err := transaction.Exec(`UPDATE short_names SET superseded_at = 0, superseded_by = '' WHERE id = $1`, holder.ID); err != nil {
			return ShortName{}, false, err
		}
		revived, err := getShortNameBy(transaction, `id = $1`, holder.ID)
		if err != nil {
			return ShortName{}, false, err
		}
		return revived, false, transaction.Commit()
	case !errors.Is(err, ErrNotFound):
		return ShortName{}, false, err
	}

	// The id the identity column hands out next is not known before the
	// insert, and the record's old name must name it as its replacement, so
	// the number is taken first and given to the insert.
	var sequence int64
	if err := transaction.QueryRow(`SELECT nextval(pg_get_serial_sequence('short_names', 'seq'))`).Scan(&sequence); err != nil {
		return ShortName{}, false, err
	}
	id := postgresstorage.FormatRecordID("short_name", sequence)
	if err := supersedeCurrent(transaction, request, id, now); err != nil {
		return ShortName{}, false, err
	}
	if _, err := transaction.Exec(`INSERT INTO short_names (seq, namespace, path, first_segment, entity_type, entity_id, created_by, reason, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		sequence, request.Namespace, request.Path, segments[0], request.EntityType, request.EntityID, request.CreatedBy, request.Reason, now); err != nil {
		return ShortName{}, false, err
	}
	created, err := getShortNameBy(transaction, `id = $1`, id)
	if err != nil {
		return ShortName{}, false, err
	}
	return created, true, transaction.Commit()
}

// supersedeCurrent marks the record's current name, if any, as replaced by
// replacementID.
func supersedeCurrent(transaction *sql.Tx, request CreateShortNameRequest, replacementID string, now int64) error {
	_, err := transaction.Exec(`UPDATE short_names SET superseded_at = $1, superseded_by = $2 WHERE namespace = $3 AND entity_type = $4 AND entity_id = $5 AND superseded_at = 0`,
		now, replacementID, request.Namespace, request.EntityType, request.EntityID)
	return err
}
