// Package facepasses runs photo-store's passes over photos and the faces in
// them as Go functions: DescribePhotos says what each new photo shows, tags
// it and marks private papers, GroupFaces gathers the faces nobody has named
// into face groups, MatchPeople proposes who is in each photo (and, with ModelCheck, asks a
// model that can see about its suggestions), and GuessFaceGroups asks models
// who each open face group is. The commands photo-describe,
// photo-group-faces, photo-match-people and photo-guess-face-groups are thin wrappers over
// them; a server can call them the same way.
//
// A pass talks to photo-store and the other services only over HTTP,
// through Options.HTTPClient, and stops when its context ends. The client
// carries every credential: a command's is stamped with its bridge credential
// (recordsaccess), and the server's own routes requests to its handlers in
// process. It never
// exits the process or reads the environment: it returns its errors, writes
// what the commands print on standard output to Output, and writes what they
// print on standard error while they carry on to DiagnosticOutput.
package facepasses

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/facegrouping"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/photos/internal/photocontext"
)

// Defaults the commands' flags and a server's settings share.
const (
	// DefaultFaceModel is the face model whose faces the passes read.
	DefaultFaceModel = "insightface-buffalo_l"
	// DefaultModelCheckRole is the model-store role MatchPeople's photo check
	// asks; its models must see images and compare faces.
	DefaultModelCheckRole = models.RolePhotoPeopleReader
	// DefaultModelCheckParallel is how many photos the photo check asks about
	// at once.
	DefaultModelCheckParallel = 3
	// DefaultSureEnough is how sure the photo check's model must be for its
	// answer to settle a link. Measured on 2026-12-28 with claude-opus-5-6 on
	// 60 links people had decided, the hard ones: at 0.85 or surer it
	// confirmed 25 of the 30 people who were there and none of the 15
	// strangers beside their nearest look-alike, and rejected nobody who was
	// there.
	DefaultSureEnough = 0.85
	// DefaultDescribeRole is the model-store role DescribePhotos asks; its
	// models must see images.
	DefaultDescribeRole = models.RolePhotoDescriber
	// DefaultDescribeLimit is how many photos DescribePhotos describes at
	// most, the newest first.
	DefaultDescribeLimit = 60
	// DefaultGuessLimit is how many groups GuessFaceGroups asks about at
	// most, the most photos first.
	DefaultGuessLimit = 20
)

// DefaultGuessModelRoles are the model-store roles GuessFaceGroups asks, each
// on its own.
func DefaultGuessModelRoles() []string {
	return []string{models.RolePhotoPeopleReader, models.RolePhotoRecordsReader}
}

// DefaultContextOnlyModelRoles are the roles of DefaultGuessModelRoles asked to
// judge from the records and whole photos, with no faces to compare.
// gpt-6-astra answered on 2026-11-06 that it cannot identify someone from
// their face or confirm a face matches a contact, while reading the records
// fine; asked without faces, it judges from the records.
func DefaultContextOnlyModelRoles() []string { return []string{models.RolePhotoRecordsReader} }

// HTTP time limits the commands give their clients: a face pass reads tens
// of thousands of faces in pages, and a model call with images can take
// minutes.
const (
	GroupFacesHTTPTimeout      = 2 * time.Minute
	MatchPeopleHTTPTimeout     = 7 * time.Minute
	GuessFaceGroupsHTTPTimeout = 7 * time.Minute
	DescribePhotosHTTPTimeout  = 7 * time.Minute
)

// SplitList turns a comma-separated list, as the -model-roles and -photos
// flags take one, into its items, dropping blanks and spaces.
func SplitList(list string) []string {
	items := []string{}
	for _, item := range strings.Split(list, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// GroupFacesOptions are what one GroupFaces run reads and writes.
type GroupFacesOptions struct {
	// FaceModel is the face model whose faces to group (-model).
	FaceModel string
	// PhotoStoreURL is photo-store's base URL.
	PhotoStoreURL string
	// DryRun decides and reports, and writes nothing (-dry-run).
	DryRun bool
	// Evaluate measures how pure groups are against the confirmed faces and
	// writes nothing (-evaluate).
	Evaluate bool
	// JoinSimilarity is how close a face must be to a group's average face
	// to join it (-join-similarity).
	JoinSimilarity float64

	HTTPClient       *http.Client
	Output           io.Writer
	DiagnosticOutput io.Writer
}

// DefaultGroupFacesOptions are photo-group-faces' flag defaults, with a
// client, no service addresses and no writers.
func DefaultGroupFacesOptions() GroupFacesOptions {
	return GroupFacesOptions{FaceModel: DefaultFaceModel,
		JoinSimilarity: facegrouping.DefaultSettings.JoinSimilarity, HTTPClient: &http.Client{Timeout: GroupFacesHTTPTimeout}}
}

// MatchPeopleOptions are what one MatchPeople run reads and writes.
type MatchPeopleOptions struct {
	// Operator is the person_ id whose photos these are, who is in every
	// chat (-operator).
	Operator string
	// SeedPerson is a person_ id to confirm on SeedPhotoIDs (-seed-person).
	SeedPerson string
	// SeedPhotoIDs are the photos SeedPerson said they are in (-seed-photos,
	// split on commas).
	SeedPhotoIDs []string
	// SeedDecidedBy is who said so, recorded as decided_by (-seed-decided-by).
	SeedDecidedBy string
	// FaceModel is the face model whose faces to match (-model).
	FaceModel string
	// PhotoStoreURL is photo-store's base URL.
	PhotoStoreURL string
	// DryRun decides and reports, and writes nothing (-dry-run).
	DryRun bool
	// ModelCheck shows a model that can see up to this many photos with
	// suggestions after matching; 0 shows none (-model-check).
	ModelCheck int
	// ModelCheckRole is the model-store role the photo check asks
	// (-model-role).
	ModelCheckRole string
	// ModelCheckParallel is how many photos it asks about at once (-parallel).
	ModelCheckParallel int
	// SureEnough is how sure the model must be, 0 to 1, for its answer to
	// confirm or reject a suggestion (-sure-enough).
	SureEnough float64
	// AskAgain asks about suggestions the photo check already answered as
	// well (-ask-again).
	AskAgain bool
	// EvaluateModelCheck asks about ModelCheck links a person already
	// decided, with the decision hidden, reports how often the model is right
	// and writes nothing (-evaluate-model-check).
	EvaluateModelCheck bool

	// MultichatURL is where multichat answers: llm-bridge-server's
	// /messaging address, whose paths have no /api. MultichatToken is the
	// bearer sent there: a bridge credential of an administrator from a
	// command line, none in the server's own process.
	MultichatURL    string
	MultichatToken  string
	JournalStoreURL string
	MessageStoreURL string
	PeopleStoreURL  string
	// BridgeURL is where llm-bridge-server answers POST /oneshot, which the
	// model check asks.
	BridgeURL string

	HTTPClient       *http.Client
	Output           io.Writer
	DiagnosticOutput io.Writer
}

// DefaultMatchPeopleOptions are photo-match-people's flag defaults, with a
// client, no service addresses and no writers.
func DefaultMatchPeopleOptions() MatchPeopleOptions {
	return MatchPeopleOptions{FaceModel: DefaultFaceModel, ModelCheckRole: DefaultModelCheckRole,
		ModelCheckParallel: DefaultModelCheckParallel, SureEnough: DefaultSureEnough, HTTPClient: &http.Client{Timeout: MatchPeopleHTTPTimeout}}
}

// GuessFaceGroupsOptions are what one GuessFaceGroups run reads and writes.
type GuessFaceGroupsOptions struct {
	// Operator is the person_ id whose photos these are (-operator); required.
	Operator string
	// ModelRoles are the model-store roles to ask, each on its own
	// (-model-roles).
	ModelRoles []string
	// ContextOnlyModelRoles are the roles of ModelRoles asked with no faces
	// to compare (-context-only-model-roles).
	ContextOnlyModelRoles []string
	// AskAgain asks about groups a model already answered as well
	// (-ask-again).
	AskAgain bool
	// Limit is how many groups to ask about at most, the most photos first
	// (-limit).
	Limit int
	// GroupID asks about this one face group only (-group).
	GroupID string
	// PhotoStoreURL is photo-store's base URL.
	PhotoStoreURL string
	// DryRun asks and prints, and writes nothing (-dry-run).
	DryRun bool

	// BridgeURL is where llm-bridge-server answers POST /oneshot.
	BridgeURL       string
	ModelStoreURL   string
	PeopleStoreURL  string
	MessageStoreURL string
	// MultichatURL and MultichatToken are as in MatchPeopleOptions.
	MultichatURL    string
	MultichatToken  string
	JournalStoreURL string

	HTTPClient       *http.Client
	Output           io.Writer
	DiagnosticOutput io.Writer
}

// DefaultGuessFaceGroupsOptions are photo-guess-face-groups' flag defaults,
// with a client, no service addresses and no writers.
func DefaultGuessFaceGroupsOptions() GuessFaceGroupsOptions {
	return GuessFaceGroupsOptions{ModelRoles: DefaultGuessModelRoles(), ContextOnlyModelRoles: DefaultContextOnlyModelRoles(), Limit: DefaultGuessLimit,
		HTTPClient: &http.Client{Timeout: GuessFaceGroupsHTTPTimeout}}
}

// DescribePhotosOptions are what one DescribePhotos run reads and writes.
type DescribePhotosOptions struct {
	// PhotoStoreURL is photo-store's base URL.
	PhotoStoreURL string
	// ModelRole is the model-store role to ask (-model-role).
	ModelRole string
	// Limit is how many photos to describe at most, the newest first
	// (-limit).
	Limit int
	// Parallel is how many model calls to make at once (-parallel).
	Parallel int
	// PhotoIDs describes these photos only, whether or not they have a
	// description (-photos).
	PhotoIDs []string
	// DryRun asks and prints, and writes nothing (-dry-run).
	DryRun bool

	// BridgeURL is where llm-bridge-server answers POST /oneshot.
	BridgeURL       string
	PeopleStoreURL  string
	MessageStoreURL string
	// MultichatURL and MultichatToken are as in MatchPeopleOptions.
	MultichatURL   string
	MultichatToken string

	HTTPClient       *http.Client
	Output           io.Writer
	DiagnosticOutput io.Writer
}

// DefaultDescribePhotosOptions are photo-describe's flag defaults, with a
// client, no service addresses and no writers.
func DefaultDescribePhotosOptions() DescribePhotosOptions {
	return DescribePhotosOptions{ModelRole: DefaultDescribeRole, Limit: DefaultDescribeLimit, Parallel: 2,
		HTTPClient: &http.Client{Timeout: DescribePhotosHTTPTimeout}}
}

// checkPlumbing refuses options that leave a pass no client or nowhere to
// write.
func checkPlumbing(client *http.Client, output, diagnosticOutput io.Writer) error {
	switch {
	case client == nil:
		return fmt.Errorf("facepasses: HTTPClient is required")
	case output == nil:
		return fmt.Errorf("facepasses: Output is required")
	case diagnosticOutput == nil:
		return fmt.Errorf("facepasses: DiagnosticOutput is required")
	}
	return nil
}

// newClient is the one photocontext client a run makes every request with.
// Diagnostics are written under a lock, since GuessFaceGroups asks its
// models at once.
func newClient(client *http.Client, diagnosticOutput io.Writer) photocontext.Client {
	return photocontext.Client{HTTP: client, Diagnostics: &lockedWriter{writer: diagnosticOutput}}
}

type lockedWriter struct {
	mutex  sync.Mutex
	writer io.Writer
}

func (l *lockedWriter) Write(data []byte) (int, error) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return l.writer.Write(data)
}

func trimURL(base string) string { return strings.TrimRight(base, "/") }
