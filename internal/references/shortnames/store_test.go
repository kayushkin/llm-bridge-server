package shortnames

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	store := New(postgrestest.NewDatabase(t, module).Open(module))
	clock := time.Unix(1_800_000_000, 0)
	store.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	if _, _, err := store.PutNamespace("messages", PutNamespaceRequest{Description: "chats", ReservedSegments: []string{"search", "contacts"}}); err != nil {
		t.Fatal(err)
	}
	return store
}

func room(path, roomID string) CreateShortNameRequest {
	return CreateShortNameRequest{Namespace: "messages", Path: path, EntityType: "multichat_room", EntityID: roomID, CreatedBy: "operator", Reason: "test"}
}

func TestAPathAndItsRecordAreFoundBothWays(t *testing.T) {
	store := openTestStore(t)
	created, isNew, err := store.CreateShortName(room("20s30s/general", "!a:chat.kayushkin.com"))
	if err != nil || !isNew {
		t.Fatalf("CreateShortName = %v, new=%v", err, isNew)
	}
	if created.ID != "short_name_000001" || created.SupersededAt != 0 {
		t.Errorf("created = %+v", created)
	}
	resolution, err := store.Resolve("messages", "20s30s/general")
	if err != nil || resolution.Current.EntityID != "!a:chat.kayushkin.com" || resolution.ShortName.ID != resolution.Current.ID {
		t.Fatalf("Resolve = %+v, %v", resolution, err)
	}
	listed, err := store.ListShortNames(ShortNameFilter{EntityType: "multichat_room", EntityID: "!a:chat.kayushkin.com"})
	if err != nil || len(listed) != 1 || listed[0].Path != "20s30s/general" {
		t.Fatalf("ListShortNames = %+v, %v", listed, err)
	}
}

func TestANewNameSupersedesTheOldOneWhichStillResolvesToIt(t *testing.T) {
	store := openTestStore(t)
	old, _, _ := store.CreateShortName(room("kat", "!kat:x"))
	renamed, isNew, err := store.CreateShortName(room("kitty", "!kat:x"))
	if err != nil || !isNew {
		t.Fatalf("rename = %v, new=%v", err, isNew)
	}
	resolution, err := store.Resolve("messages", "kat")
	if err != nil {
		t.Fatal(err)
	}
	if resolution.ShortName.ID != old.ID || resolution.ShortName.SupersededBy != renamed.ID || resolution.Current.ID != renamed.ID {
		t.Errorf("resolving the old name = %+v, want it superseded by %s and pointing at it", resolution, renamed.ID)
	}
	current, _ := store.ListShortNames(ShortNameFilter{Namespace: "messages"})
	if len(current) != 1 || current[0].Path != "kitty" {
		t.Errorf("current names = %+v, want only kitty", current)
	}
	everything, _ := store.ListShortNames(ShortNameFilter{Namespace: "messages", IncludeSuperseded: true})
	if len(everything) != 2 {
		t.Errorf("with superseded = %d names, want 2", len(everything))
	}
	// Taking the old name back makes it current again rather than minting a row.
	back, isNew, err := store.CreateShortName(room("kat", "!kat:x"))
	if err != nil || isNew || back.ID != old.ID || back.SupersededAt != 0 {
		t.Fatalf("taking kat back = %+v new=%v %v", back, isNew, err)
	}
	again, _ := store.Resolve("messages", "kitty")
	if again.Current.ID != old.ID {
		t.Errorf("kitty now resolves to current %s, want %s", again.Current.ID, old.ID)
	}
}

func TestAPathIsNeverHandedToAnotherRecord(t *testing.T) {
	store := openTestStore(t)
	store.CreateShortName(room("kat", "!first:x"))
	if _, _, err := store.CreateShortName(room("kat", "!second:x")); !errors.Is(err, ErrConflict) {
		t.Fatalf("a current path given to another room = %v, want a conflict", err)
	}
	store.CreateShortName(room("kat-moreno", "!first:x"))
	_, _, err := store.CreateShortName(room("kat", "!second:x"))
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "never reused") {
		t.Fatalf("a superseded path given to another room = %v, want a conflict saying paths are never reused", err)
	}
	if _, isNew, err := store.CreateShortName(room("kat-moreno", "!first:x")); err != nil || isNew {
		t.Errorf("the same record asking for its own current name = new=%v %v, want 200 and no change", isNew, err)
	}
}

func TestPathsAndRequestsTheStoreRefuses(t *testing.T) {
	store := openTestStore(t)
	for _, path := range []string{"", "Kat", "kat moreno", "kat--moreno", "-kat", "kat/", "a/b/c/d", "kät", strings.Repeat("a", 41)} {
		if _, _, err := store.CreateShortName(room(path, "!a:x")); !errors.Is(err, ErrInvalid) {
			t.Errorf("path %q = %v, want invalid", path, err)
		}
	}
	if _, _, err := store.CreateShortName(room("search", "!a:x")); !errors.Is(err, ErrConflict) {
		t.Errorf("a reserved first segment = %v, want a conflict", err)
	}
	if _, _, err := store.CreateShortName(room("kat/search", "!a:x")); err != nil {
		t.Errorf("a reserved word past the first segment = %v, want it allowed", err)
	}
	unknownNamespace := room("kat", "!a:x")
	unknownNamespace.Namespace = "sessions"
	if _, _, err := store.CreateShortName(unknownNamespace); !errors.Is(err, ErrInvalid) {
		t.Errorf("an unknown namespace = %v, want invalid", err)
	}
	for name, change := range map[string]func(*CreateShortNameRequest){
		"no reason":       func(r *CreateShortNameRequest) { r.Reason = " " },
		"no created_by":   func(r *CreateShortNameRequest) { r.CreatedBy = "" },
		"no entity_id":    func(r *CreateShortNameRequest) { r.EntityID = "" },
		"bad entity_type": func(r *CreateShortNameRequest) { r.EntityType = "Room" },
	} {
		request := room("someone", "!b:x")
		change(&request)
		if _, _, err := store.CreateShortName(request); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s = %v, want invalid", name, err)
		}
	}
}

func TestReservingASegmentInUseIsRefusedWithTheNames(t *testing.T) {
	store := openTestStore(t)
	store.CreateShortName(room("emoji/fans", "!a:x"))
	_, _, err := store.PutNamespace("messages", PutNamespaceRequest{ReservedSegments: []string{"search", "emoji"}})
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "messages/emoji/fans") {
		t.Fatalf("reserving emoji = %v, want a conflict naming messages/emoji/fans", err)
	}
	namespace, created, err := store.PutNamespace("messages", PutNamespaceRequest{Description: "chats", ReservedSegments: []string{"search", "search", "discord"}})
	if err != nil || created {
		t.Fatalf("replacing the namespace = created=%v %v", created, err)
	}
	if strings.Join(namespace.ReservedSegments, ",") != "discord,search" {
		t.Errorf("reserved = %v, want discord,search de-duplicated and sorted", namespace.ReservedSegments)
	}
}

func TestTheRoutesAnswerWithTheContractsStatuses(t *testing.T) {
	store := openTestStore(t)
	mux := http.NewServeMux()
	RegisterHandlers(mux, store)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(method, path, bytes.NewBufferString(body)))
		return recorder
	}
	body := `{"namespace":"messages","path":"nyc","entity_type":"multichat_room","entity_id":"!nyc:x","created_by":"operator","reason":"the NYC group"}`
	if got := call("POST", "/short-names", body); got.Code != http.StatusCreated {
		t.Fatalf("POST new = %d %s", got.Code, got.Body)
	}
	if got := call("POST", "/short-names", body); got.Code != http.StatusOK {
		t.Errorf("POST again = %d, want 200", got.Code)
	}
	if got := call("POST", "/short-names", strings.Replace(body, "!nyc:x", "!other:x", 1)); got.Code != http.StatusConflict {
		t.Errorf("POST taken = %d, want 409", got.Code)
	}
	if got := call("POST", "/short-names", strings.Replace(body, `"reason"`, `"reasn"`, 1)); got.Code != http.StatusBadRequest {
		t.Errorf("POST unknown key = %d, want 400", got.Code)
	}
	resolved := call("GET", "/short-names/resolve?namespace=messages&path=nyc", "")
	var resolution Resolution
	if resolved.Code != http.StatusOK || json.Unmarshal(resolved.Body.Bytes(), &resolution) != nil || resolution.Current.EntityID != "!nyc:x" {
		t.Errorf("resolve = %d %s", resolved.Code, resolved.Body)
	}
	if got := call("GET", "/short-names/resolve?namespace=messages&path=nobody", ""); got.Code != http.StatusNotFound {
		t.Errorf("resolve unknown = %d, want 404", got.Code)
	}
	if got := call("GET", "/short-names/short_name_000001", ""); got.Code != http.StatusOK {
		t.Errorf("get by id = %d", got.Code)
	}
	if got := call("GET", "/short-names?entity_id=!nyc:x", ""); got.Code != http.StatusBadRequest {
		t.Errorf("entity_id without entity_type = %d, want 400", got.Code)
	}
	if got := call("PUT", "/namespaces/sessions", `{"description":"agent sessions","reserved_segments":[]}`); got.Code != http.StatusCreated {
		t.Errorf("PUT new namespace = %d %s", got.Code, got.Body)
	}
	if got := call("GET", "/health", ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"current_short_names":1`) {
		t.Errorf("health = %d %s", got.Code, got.Body)
	}
}
