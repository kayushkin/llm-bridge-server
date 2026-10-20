package shortnamestore

// Namespace is a page that has short names under it.
type Namespace struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// ReservedSegments are first segments no short name may start with,
	// because the page uses them for its own sub-pages.
	ReservedSegments []string `json:"reserved_segments"`
	CreatedAt        int64    `json:"created_at"`
	UpdatedAt        int64    `json:"updated_at"`
}

// ShortName is one name that reaches one record.
type ShortName struct {
	ID         string `json:"id"`
	Namespace  string `json:"namespace"`
	Path       string `json:"path"`
	EntityType string `json:"entity_type"`
	// EntityID is the owning store's id for the record, verbatim.
	EntityID  string `json:"entity_id"`
	CreatedBy string `json:"created_by"`
	Reason    string `json:"reason"`
	CreatedAt int64  `json:"created_at"`
	// SupersededAt and SupersededBy are 0 and "" while the name is current.
	SupersededAt int64  `json:"superseded_at"`
	SupersededBy string `json:"superseded_by"`
}

// Resolution answers GET /short-names/resolve: the name asked for, and the
// record's current name, which is the same row when the name is current.
type Resolution struct {
	ShortName ShortName `json:"short_name"`
	Current   ShortName `json:"current"`
}

// PutNamespaceRequest is the body of PUT /namespaces/{name}.
type PutNamespaceRequest struct {
	Description      string   `json:"description"`
	ReservedSegments []string `json:"reserved_segments"`
}

// CreateShortNameRequest is the body of POST /short-names.
type CreateShortNameRequest struct {
	Namespace  string `json:"namespace"`
	Path       string `json:"path"`
	EntityType string `json:"entity_type"`
	EntityID   string `json:"entity_id"`
	CreatedBy  string `json:"created_by"`
	Reason     string `json:"reason"`
}

// Counts answers GET /health.
type Counts struct {
	Namespaces        int `json:"namespaces"`
	ShortNames        int `json:"short_names"`
	CurrentShortNames int `json:"current_short_names"`
}
