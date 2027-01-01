package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/login"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionfiles"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/filestorage/files"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// fakeFileStore is file-store as this server uses it for session files: the
// limits, an upload, and content with the headers file-store sends.
type fakeFileStore struct {
	mu               sync.Mutex
	maximumFileBytes int64
	uploads          map[string][]byte
	contentTypes     map[string]string
	ownerRefs        map[string]string
}

func newFakeFileStore() *fakeFileStore {
	return &fakeFileStore{maximumFileBytes: 1024, uploads: map[string][]byte{}, contentTypes: map[string]string{}, ownerRefs: map[string]string{}}
}

func (fake *fakeFileStore) CurrentLimits() files.Limits {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return files.Limits{MaximumFileBytes: fake.maximumFileBytes}
}

func (fake *fakeFileStore) Accept(content io.Reader, _ int64, contentType string, file files.NewFile) (*files.File, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	body, err := io.ReadAll(content)
	if err != nil {
		return nil, err
	}
	id := "file_00000" + string(rune('1'+len(fake.uploads)))
	fake.uploads[id] = body
	fake.contentTypes[id] = contentType
	fake.ownerRefs[id] = file.OwnerRef
	return &files.File{ID: id, Filename: file.Filename, SizeBytes: int64(len(body)), ContentType: contentType}, nil
}

func (fake *fakeFileStore) LinkContent(file *files.File, destination string) error {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return os.WriteFile(destination, fake.uploads[file.ID], 0o400)
}

func (fake *fakeFileStore) ServeContentOf(w http.ResponseWriter, r *http.Request, id, inline string) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	body, held := fake.uploads[id]
	if !held {
		http.NotFound(w, nil)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if inline == "true" {
		w.Header().Set("Content-Type", fake.contentTypes[id])
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment")
	}
	w.Header().Set("ETag", `"`+id+`"`)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

func testServerWithFileStore(t *testing.T) (*Server, *store.Store, *fakeFileStore, string) {
	t.Helper()
	dir := t.TempDir()
	st := newTestBridgeStore(t)
	fake := newFakeFileStore()
	sessionFilesDir := filepath.Join(dir, "session-files")
	cfg := &config.Config{
		ImagesDir:       filepath.Join(dir, "images"),
		BridgePrefsPath: filepath.Join(dir, "prefs.json"),
		SessionFilesDir: sessionFilesDir,
		ListenAddr:      "127.0.0.1:8160",
	}
	testAuthorizationConfig(cfg)
	srv := New(st, nil, nil, nil, testModelStore(t), nil, cfg)
	enableTestSessionEvents(t, srv, st)
	srv.fileStore = fake
	return srv, st, fake, sessionFilesDir
}

func shareRequest(sessionID, filename, contentType string, body []byte) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/sessions/"+sessionID+"/files?filename="+filename, bytes.NewReader(body))
	request.Header.Set("Content-Type", contentType)
	return request
}

func TestTheUserSharesAFileIntoASession(t *testing.T) {
	srv, st, fake, sessionFilesDir := testServerWithFileStore(t)
	newSessionForSignals(t, st, "br_files", msg.SessionTypeInteractive)
	events := srv.harness.Subscribe("br_files")

	recorder := httptest.NewRecorder()
	asInternalService(srv).ServeHTTP(recorder, shareRequest("br_files", "chart.png", "image/png", []byte("PNGBYTES")))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("share: %d %s", recorder.Code, recorder.Body)
	}
	var shared msg.SessionFile
	if err := json.Unmarshal(recorder.Body.Bytes(), &shared); err != nil {
		t.Fatal(err)
	}
	if shared.SharedBy != msg.SessionFileSharedByUser || shared.Filename != "chart.png" || shared.MediaType != "image/png" || shared.SizeBytes != 8 {
		t.Errorf("shared = %+v", shared)
	}
	if fake.ownerRefs[shared.FileID] != "br_files" {
		t.Errorf("file-store got owner %q", fake.ownerRefs[shared.FileID])
	}

	// The agent reads the same bytes at the path the record gives.
	wantPath := filepath.Join(sessionFilesDir, "br_files", shared.FileID, "chart.png")
	if shared.Path != wantPath {
		t.Errorf("path = %q, want %q", shared.Path, wantPath)
	}
	if onDisk, err := os.ReadFile(shared.Path); err != nil || string(onDisk) != "PNGBYTES" {
		t.Errorf("agent copy = %q, %v", onDisk, err)
	}
	if inSession, _ := os.ReadDir(filepath.Join(sessionFilesDir, "br_files")); len(inSession) != 1 {
		t.Errorf("the session's directory holds %v, want the file's folder alone", inSession)
	}

	listed, err := st.ListSessionFiles("br_files")
	if err != nil || len(listed) != 1 || listed[0].FileID != shared.FileID {
		t.Errorf("listed = %+v, %v", listed, err)
	}

	select {
	case stored := <-events:
		if stored.Event.Type != msg.EventSessionFile || stored.Event.SessionFile == nil || stored.Event.SessionFile.FileID != shared.FileID {
			t.Errorf("event = %+v", stored.Event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no session_file event reached a subscriber")
	}

	// The bytes come back through this server with file-store's headers.
	recorder = httptest.NewRecorder()
	asInternalService(srv).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/sessions/br_files/files/"+shared.FileID+"/content?inline=true", nil))
	if recorder.Code != http.StatusOK || recorder.Body.String() != "PNGBYTES" {
		t.Fatalf("content: %d %q", recorder.Code, recorder.Body)
	}
	if recorder.Header().Get("Content-Security-Policy") == "" || recorder.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("content lost file-store's safety headers: %v", recorder.Header())
	}

	// A browser that holds the bytes asks whether they still stand, and is
	// told so without getting them again. It is refused like any other reader
	// where the file is not reachable.
	etag := recorder.Header().Get("ETag")
	revalidate := func(sessionID string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/sessions/"+sessionID+"/files/"+shared.FileID+"/content?inline=true", nil)
		request.Header.Set("If-None-Match", etag)
		recorder := httptest.NewRecorder()
		asInternalService(srv).ServeHTTP(recorder, request)
		return recorder
	}
	if held := revalidate("br_files"); held.Code != http.StatusNotModified || held.Body.Len() != 0 {
		t.Errorf("held bytes asked about again: %d and %d bytes, want 304 and none", held.Code, held.Body.Len())
	}

	// A file is reached only through the session it was shared into.
	newSessionForSignals(t, st, "br_other", msg.SessionTypeInteractive)
	recorder = httptest.NewRecorder()
	asInternalService(srv).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/sessions/br_other/files/"+shared.FileID+"/content", nil))
	if recorder.Code != http.StatusNotFound {
		t.Errorf("another session's file: %d, want 404", recorder.Code)
	}
	if held := revalidate("br_other"); held.Code != http.StatusNotFound {
		t.Errorf("another session's file asked about with its ETag: %d, want 404", held.Code)
	}
}

func TestAShareIsRefusedBeforeItIsKept(t *testing.T) {
	srv, st, fake, sessionFilesDir := testServerWithFileStore(t)
	newSessionForSignals(t, st, "br_files", msg.SessionTypeInteractive)
	cases := []struct {
		name     string
		request  *http.Request
		wantCode int
	}{
		{"a path for a name", shareRequest("br_files", "..%2Fescape.txt", "text/plain", []byte("x")), http.StatusBadRequest},
		{"no name", shareRequest("br_files", "", "text/plain", []byte("x")), http.StatusBadRequest},
		{"no content type", shareRequest("br_files", "a.txt", "", []byte("x")), http.StatusBadRequest},
		{"larger than file-store takes", shareRequest("br_files", "big.bin", "application/octet-stream", bytes.Repeat([]byte("x"), 2048)), http.StatusRequestEntityTooLarge},
		{"no such session", shareRequest("br_missing", "a.txt", "text/plain", []byte("x")), http.StatusNotFound},
	}
	for _, c := range cases {
		recorder := httptest.NewRecorder()
		asInternalService(srv).ServeHTTP(recorder, c.request)
		if recorder.Code != c.wantCode {
			t.Errorf("%s: %d %s, want %d", c.name, recorder.Code, recorder.Body, c.wantCode)
		}
	}
	if len(fake.uploads) != 0 {
		t.Errorf("file-store kept %d refused uploads", len(fake.uploads))
	}
	files, _ := filepath.Glob(filepath.Join(sessionFilesDir, "*", "*"))
	if len(files) != 0 {
		t.Errorf("refused uploads left files on disk: %v", files)
	}
}

func TestAnAgentSharesIntoItsOwnSessionAndNoOther(t *testing.T) {
	srv, st, _, _ := testServerWithFileStore(t)
	session := newSessionForSignals(t, st, "br_agent", msg.SessionTypeInteractive)
	newSessionForSignals(t, st, "br_neighbor", msg.SessionTypeInteractive)

	environment := map[string]string{}
	for _, variable := range srv.login.SessionPostingEnvironment(session) {
		name, value, _ := strings.Cut(variable, "=")
		environment[name] = value
	}
	token := environment[login.SessionPostingTokenEnvironmentVariable]
	if token == "" || environment[login.SessionFilesURLEnvironmentVariable] != "http://127.0.0.1:8160/sessions/br_agent/files" {
		t.Fatalf("child environment = %v", environment)
	}

	withToken := func(request *http.Request) *httptest.ResponseRecorder {
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		srv.ServeHTTP(recorder, request)
		return recorder
	}

	recorder := withToken(shareRequest("br_agent", "plot.png", "image/png", []byte("PLOT")))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("agent share into its own session: %d %s", recorder.Code, recorder.Body)
	}
	var shared msg.SessionFile
	json.Unmarshal(recorder.Body.Bytes(), &shared)
	if shared.SharedBy != msg.SessionFileSharedByAgent {
		t.Errorf("shared_by = %q, want agent", shared.SharedBy)
	}

	if code := withToken(shareRequest("br_neighbor", "plot.png", "image/png", []byte("PLOT"))).Code; code != http.StatusNotFound {
		t.Errorf("agent share into another session: %d, want 404", code)
	}
	// The token opens the share route and nothing else — not even reading
	// its own session's files back.
	if code := withToken(httptest.NewRequest(http.MethodGet, "/sessions/br_agent/files", nil)).Code; code != http.StatusUnauthorized {
		t.Errorf("token on the list route: %d, want 401", code)
	}
	// Send takes the token only for a delegate this session started
	// (delegate_sessions.go), which its own session is not.
	if code := withToken(httptest.NewRequest(http.MethodPost, "/sessions/br_agent/send", strings.NewReader(`{"message":"x"}`))).Code; code != http.StatusNotFound {
		t.Errorf("token on send to its own session: %d, want 404", code)
	}
}

func TestAnAgentSaysWhereTheFileItSharesCameFrom(t *testing.T) {
	srv, st, _, _ := testServerWithFileStore(t)
	session := newSessionForSignals(t, st, "br_origin", msg.SessionTypeInteractive)
	token := postingTokenOf(t, srv, session)
	events := srv.harness.Subscribe("br_origin")

	request := shareRequest("br_origin", "hood.png", "image/png", []byte("HOOD"))
	request.URL.RawQuery += "&source_path=" + url.QueryEscape("/work/renders/hood one.png")
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("agent share with source_path: %d %s", recorder.Code, recorder.Body)
	}
	if !strings.Contains(recorder.Body.String(), `"source_path":"/work/renders/hood one.png"`) || strings.Contains(recorder.Body.String(), `"generation"`) {
		t.Errorf("answer = %s, want source_path and no generation", recorder.Body)
	}
	var shared msg.SessionFile
	if err := json.Unmarshal(recorder.Body.Bytes(), &shared); err != nil {
		t.Fatal(err)
	}

	recorder = httptest.NewRecorder()
	asInternalService(srv).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/sessions/br_origin/files", nil))
	var listed []msg.SessionFile
	if err := json.Unmarshal(recorder.Body.Bytes(), &listed); err != nil || len(listed) != 1 || listed[0].SourcePath != "/work/renders/hood one.png" || listed[0].Generation != nil {
		t.Errorf("list = %d %s (%v)", recorder.Code, recorder.Body, err)
	}

	select {
	case stored := <-events:
		if stored.Event.SessionFile == nil || stored.Event.SessionFile.FileID != shared.FileID || stored.Event.SessionFile.SourcePath != "/work/renders/hood one.png" {
			t.Errorf("event = %+v", stored.Event.SessionFile)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no session_file event reached a subscriber")
	}
}

func TestOnlyTheSessionsAgentMayStateASourcePath(t *testing.T) {
	srv, st, fake, _ := testServerWithFileStore(t)
	newSessionForSignals(t, st, "br_upload", msg.SessionTypeInteractive)
	request := shareRequest("br_upload", "hood.png", "image/png", []byte("HOOD"))
	request.URL.RawQuery += "&source_path=" + url.QueryEscape("/work/renders/hood.png")
	recorder := httptest.NewRecorder()
	asInternalService(srv).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "source_path_not_accepted") {
		t.Errorf("person's share with source_path: %d %s, want 400 source_path_not_accepted", recorder.Code, recorder.Body)
	}
	if len(fake.uploads) != 0 {
		t.Errorf("file-store kept %d refused uploads", len(fake.uploads))
	}
}

func TestAStatedSourcePathMustBeAPlainAbsolutePath(t *testing.T) {
	srv, st, fake, _ := testServerWithFileStore(t)
	session := newSessionForSignals(t, st, "br_badpath", msg.SessionTypeInteractive)
	token := postingTokenOf(t, srv, session)
	for name, sourcePath := range map[string]string{
		"empty":               "",
		"relative":            "renders/hood.png",
		"longer than allowed": "/" + strings.Repeat("a", sessionfiles.MaximumSourcePathBytes),
		"a control character": "/work/renders/hood\n.png",
	} {
		request := shareRequest("br_badpath", "hood.png", "image/png", []byte("HOOD"))
		request.URL.RawQuery += "&source_path=" + url.QueryEscape(sourcePath)
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		srv.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "invalid_source_path") {
			t.Errorf("%s: %d %s, want 400 invalid_source_path", name, recorder.Code, recorder.Body)
		}
	}
	if len(fake.uploads) != 0 {
		t.Errorf("file-store kept %d refused uploads", len(fake.uploads))
	}
}

func TestASessionPostingTokenIsNoOtherKindOfCredential(t *testing.T) {
	srv, _ := testServer(t)
	codec := srv.harnessChildTokenSigner
	token := codec.EncodeSessionPostingToken("br_1", "spawn_1")
	if sessionID, spawnKey, err := codec.DecodeSessionPostingToken(token); err != nil || sessionID != "br_1" || spawnKey != "spawn_1" {
		t.Fatalf("round trip: %q %q, %v", sessionID, spawnKey, err)
	}
	if _, err := codec.DecodeSessionAgentToken(token); err == nil {
		t.Error("a session posting token verified as a session agent token")
	}
	agentToken := codec.EncodeSessionAgentToken(login.SessionAgentTokenClaims{PrincipalID: "principal_000001", SessionID: "br_1", ExpiresAt: time.Now().Add(time.Hour)})
	if _, _, err := codec.DecodeSessionPostingToken(agentToken); err == nil {
		t.Error("a session agent token verified as a session posting token")
	}
	forged := strings.TrimSuffix(token, token[len(token)-4:]) + "AAAA"
	if _, _, err := codec.DecodeSessionPostingToken(forged); err == nil {
		t.Error("a token with a changed signature verified")
	}
}

func TestNoChildIsGivenTheFileStoreToken(t *testing.T) {
	for _, name := range config.SecretEnvironmentVariableNames() {
		if name == config.FileStoreServiceTokenEnvironmentVariable {
			return
		}
	}
	t.Fatalf("%s reads every file file-store holds and is not stripped from harness children", config.FileStoreServiceTokenEnvironmentVariable)
}

func TestAnUnpromptedTurnRetiresTheQuestionItMovedPast(t *testing.T) {
	srv, st := testServer(t)
	newSessionForSignals(t, st, "br_q", msg.SessionTypeInteractive)
	if err := st.CreateSignal(&store.Signal{ID: "sig_stale", SessionID: "br_q", Kind: msg.SignalKindQuestion,
		Source: msg.SignalSourceDerived, Surface: msg.SignalSurfaceChat, Title: "Ready for dialog-wording check", State: msg.SignalStateOpen}); err != nil {
		t.Fatal(err)
	}
	srv.signals.OnUnpromptedTurnStart("br_q", &msg.Event{Type: msg.EventUserMessage})
	if open := openSignals(t, st, "br_q"); len(open) != 0 {
		t.Errorf("open after an unprompted turn started: %+v", open)
	}
}
