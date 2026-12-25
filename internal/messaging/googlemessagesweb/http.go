package googlemessagesweb

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("write answer: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, err error) {
	log.Printf("%d: %v", status, err)
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func bearerTokenMatches(r *http.Request, want string) bool {
	got, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found {
		got = r.URL.Query().Get("access_token")
	}
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func decodeJSON(r *http.Request, into any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return fmt.Errorf("decode request: %w", err)
	}
	return nil
}

// ExtensionAPI serves the Chrome extension on the Mac.
type ExtensionAPI struct {
	Bridge         *Bridge
	Store          *Store
	Token          string
	PublicBaseURL  string
	ExtensionFiles fs.FS
	activity       *extensionActivity

	// pausedUntil is when the extension may act again. It lives in memory
	// only: a restart ends a pause, and a pause outlives no one who set it.
	pauseMutex  sync.Mutex
	pausedUntil time.Time
}

// Register mounts the extension routes. Every route but /health needs the
// extension token.
func (a *ExtensionAPI) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /extension/package.tar.gz", a.authorized(a.servePackage))
	mux.HandleFunc("GET /extension/version", a.authorized(a.serveVersion))
	mux.HandleFunc("POST /extension/conversations", a.authorized(a.receiveConversations))
	mux.HandleFunc("POST /extension/messages/unknown", a.authorized(a.answerUnknownMessages))
	mux.HandleFunc("POST /extension/messages", a.authorized(a.receiveMessages))
	mux.HandleFunc("GET /extension/work", a.authorized(a.serveWork))
	mux.HandleFunc("POST /extension/outbox/{outbox_id}/result", a.authorized(a.receiveSendResult))
	mux.HandleFunc("POST /extension/withheld-images/{withheld_image_id}/result", a.authorized(a.receiveApprovedImage))
	mux.HandleFunc("PUT /extension/tab-report", a.authorized(a.receiveTabReport))
	mux.HandleFunc("POST /extension/log", a.authorized(a.receiveLog))
	mux.HandleFunc("PUT /extension/pause", a.authorized(a.setPause))
	mux.HandleFunc("GET /conversations", a.authorized(a.listConversations))
}

// MaximumPause is the longest the extension can be told to sit still.
const MaximumPause = 15 * time.Minute

// setPause tells the extension to do nothing for a while, so a person or an
// agent can use the Messages tab without the extension navigating it. Zero
// seconds ends a pause.
func (a *ExtensionAPI) setPause(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Seconds *int `json:"seconds"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if request.Seconds == nil || *request.Seconds < 0 || time.Duration(*request.Seconds)*time.Second > MaximumPause {
		writeError(w, http.StatusBadRequest, fmt.Errorf("seconds is required, from 0 to %d", int(MaximumPause/time.Second)))
		return
	}
	until := time.Now().Add(time.Duration(*request.Seconds) * time.Second)
	a.pauseMutex.Lock()
	a.pausedUntil = until
	a.pauseMutex.Unlock()
	log.Printf("extension paused for %d seconds", *request.Seconds)
	writeJSON(w, http.StatusOK, map[string]int64{"paused_until_ms": until.UnixMilli()})
}

func (a *ExtensionAPI) listConversations(w http.ResponseWriter, r *http.Request) {
	conversations, err := a.Store.ListConversations()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": conversations})
}

func (a *ExtensionAPI) authorized(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !bearerTokenMatches(r, a.Token) {
			writeError(w, http.StatusUnauthorized, fmt.Errorf("missing or wrong extension token"))
			return
		}
		next(w, r)
	}
}

// ExtensionVersion reads the version in the embedded manifest.json.
func ExtensionVersion(files fs.FS) (string, error) {
	data, err := fs.ReadFile(files, "manifest.json")
	if err != nil {
		return "", err
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("manifest.json: %w", err)
	}
	if manifest.Version == "" {
		return "", fmt.Errorf("manifest.json has no version")
	}
	return manifest.Version, nil
}

func (a *ExtensionAPI) serveVersion(w http.ResponseWriter, r *http.Request) {
	version, err := ExtensionVersion(a.ExtensionFiles)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"version": version})
}

// servePackage sends the extension's files as a tarball, plus config.json
// naming this server. token.txt is not in it: the Mac writes that itself.
func (a *ExtensionAPI) servePackage(w http.ResponseWriter, r *http.Request) {
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	addFile := func(name string, data []byte) error {
		if err := tarWriter.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))}); err != nil {
			return err
		}
		_, err := tarWriter.Write(data)
		return err
	}
	err := fs.WalkDir(a.ExtensionFiles, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(a.ExtensionFiles, path)
		if err != nil {
			return err
		}
		return addFile(path, data)
	})
	if err == nil {
		config, _ := json.MarshalIndent(map[string]string{"server_base_url": a.PublicBaseURL}, "", "  ")
		err = addFile("config.json", config)
	}
	if err == nil {
		err = tarWriter.Close()
	}
	if err == nil {
		err = gzipWriter.Close()
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Write(buffer.Bytes())
}

type conversationsRequest struct {
	Conversations []struct {
		ConversationID string `json:"conversation_id"`
		Name           string `json:"name"`
	} `json:"conversations"`
}

func (a *ExtensionAPI) receiveConversations(w http.ResponseWriter, r *http.Request) {
	var request conversationsRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	for _, conversation := range request.Conversations {
		if conversation.ConversationID == "" || conversation.Name == "" {
			writeError(w, http.StatusBadRequest, fmt.Errorf("every conversation needs conversation_id and name"))
			return
		}
		if err := a.Bridge.RenameConversation(r.Context(), conversation.ConversationID, conversation.Name); err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"conversations": len(request.Conversations)})
}

func (a *ExtensionAPI) answerUnknownMessages(w http.ResponseWriter, r *http.Request) {
	var request struct {
		// ConversationID is what the extension has named since version 0.5.0.
		ConversationID string   `json:"conversation_id"`
		MessageIDs     []string `json:"message_ids"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	answer, err := a.Bridge.WhatIsUnknownIn(request.ConversationID, request.MessageIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

type messagesRequest struct {
	ConversationID   string        `json:"conversation_id"`
	ConversationName string        `json:"conversation_name"`
	Messages         []PageMessage `json:"messages"`
}

func (a *ExtensionAPI) receiveMessages(w http.ResponseWriter, r *http.Request) {
	var request messagesRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if request.ConversationName == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("conversation_name is required"))
		return
	}
	result, err := a.Bridge.IngestMessages(r.Context(), request.ConversationID, request.ConversationName, request.Messages)
	if err != nil {
		log.Printf("ingest %s: posted %d before failing", request.ConversationID, len(result.Posted))
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if len(result.Posted) > 0 {
		log.Printf("conversation %s: posted %d, already had %d", request.ConversationID, len(result.Posted), len(result.AlreadyKnown))
	}
	writeJSON(w, http.StatusOK, result)
}

// extensionWork is what one pass of the extension is to do.
type extensionWork struct {
	PausedUntilMilliseconds int64           `json:"paused_until_ms"`
	Outbox                  []OutboxItem    `json:"outbox"`
	ImagesToSave            []WithheldImage `json:"images_to_save"`
}

// serveWork answers the extension's one request per pass: whether it is
// paused, and if not, the replies it should type, claimed so no pass types one
// twice, and the approved images it should read, handed out until it says how
// that went, since reading one twice does no harm. A paused extension is
// handed nothing.
func (a *ExtensionAPI) serveWork(w http.ResponseWriter, r *http.Request) {
	a.activity.askedForWork(time.Now())
	a.pauseMutex.Lock()
	pausedUntil := a.pausedUntil
	a.pauseMutex.Unlock()
	if time.Now().Before(pausedUntil) {
		writeJSON(w, http.StatusOK, extensionWork{PausedUntilMilliseconds: pausedUntil.UnixMilli(), Outbox: []OutboxItem{}, ImagesToSave: []WithheldImage{}})
		return
	}
	// Read before the replies are claimed: a failure after the claim would
	// lose them.
	images, err := a.Store.ApprovedImages()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	items, err := a.Store.ClaimQueuedOutbox()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if items == nil {
		items = []OutboxItem{}
	}
	writeJSON(w, http.StatusOK, extensionWork{Outbox: items, ImagesToSave: images})
}

// Outcomes of the extension's attempt to read an approved image.
const (
	ReadOutcomeRead   = "read"
	ReadOutcomeFailed = "failed"
)

func (a *ExtensionAPI) receiveApprovedImage(w http.ResponseWriter, r *http.Request) {
	withheldImageID, err := strconv.ParseInt(r.PathValue("withheld_image_id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("withheld_image_id: %w", err))
		return
	}
	var request struct {
		Outcome    string `json:"outcome"`
		MimeType   string `json:"mime_type"`
		DataBase64 string `json:"data_base64"`
		Error      string `json:"error"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	switch request.Outcome {
	case ReadOutcomeRead:
		data, decodeErr := base64.StdEncoding.DecodeString(request.DataBase64)
		if decodeErr != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("data_base64: %w", decodeErr))
			return
		}
		if len(data) == 0 {
			writeError(w, http.StatusBadRequest, fmt.Errorf("data_base64 holds no image"))
			return
		}
		err = a.Bridge.SaveApprovedImage(r.Context(), withheldImageID, request.MimeType, data)
	case ReadOutcomeFailed:
		err = a.Bridge.FailApprovedImage(withheldImageID, request.Error)
	default:
		writeError(w, http.StatusBadRequest, fmt.Errorf("outcome must be %q or %q", ReadOutcomeRead, ReadOutcomeFailed))
		return
	}
	if err != nil {
		writeError(w, statusOfImageSavingError(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"outcome": request.Outcome})
}

// receiveTabReport takes the extension's word, each minute, on whether a tab
// is bridging and if not why, for the health check to repeat.
func (a *ExtensionAPI) receiveTabReport(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Report string `json:"report"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if request.Report == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("report is required"))
		return
	}
	if a.activity.reportedTab(request.Report, time.Now()) {
		log.Printf("extension tab: %s", request.Report)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *ExtensionAPI) receiveSendResult(w http.ResponseWriter, r *http.Request) {
	outboxID, err := strconv.ParseInt(r.PathValue("outbox_id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("outbox_id: %w", err))
		return
	}
	var request struct {
		Outcome   string `json:"outcome"`
		MessageID string `json:"message_id"`
		Error     string `json:"error"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := a.Bridge.FinishSend(r.Context(), outboxID, request.Outcome, request.MessageID, request.Error); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	log.Printf("outbox %d: %s %s", outboxID, request.Outcome, request.Error)
	writeJSON(w, http.StatusOK, map[string]string{"outcome": request.Outcome})
}

// receiveLog writes what the extension reports into this service's journal,
// so a failure on the Mac shows up here.
func (a *ExtensionAPI) receiveLog(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Level   string `json:"level"`
		Message string `json:"message"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	log.Printf("extension %s: %s", request.Level, request.Message)
	w.WriteHeader(http.StatusNoContent)
}

// AppserviceAPI serves Synapse's calls to the appservice.
type AppserviceAPI struct {
	Bridge          *Bridge
	Store           *Store
	HomeserverToken string
	OperatorUserID  string
}

// Register mounts the appservice routes.
func (a *AppserviceAPI) Register(mux *http.ServeMux) {
	mux.HandleFunc("PUT /_matrix/app/v1/transactions/{transaction_id}", a.authorized(a.receiveTransaction))
	mux.HandleFunc("GET /_matrix/app/v1/users/{user_id}", a.authorized(a.answerUserQuery))
	mux.HandleFunc("GET /_matrix/app/v1/rooms/{room_alias}", a.authorized(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"errcode": "M_NOT_FOUND", "error": "this bridge has no room aliases"})
	}))
	mux.HandleFunc("POST /_matrix/app/v1/ping", a.authorized(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, map[string]any{}) }))
}

func (a *AppserviceAPI) authorized(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !bearerTokenMatches(r, a.HomeserverToken) {
			writeJSON(w, http.StatusForbidden, map[string]string{"errcode": "M_FORBIDDEN", "error": "wrong hs_token"})
			return
		}
		next(w, r)
	}
}

// answerUserQuery says a puppet exists only once this bridge made it.
func (a *AppserviceAPI) answerUserQuery(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusNotFound, map[string]string{"errcode": "M_NOT_FOUND", "error": "puppets are made by the bridge, not on request"})
}

type matrixEvent struct {
	Type    string          `json:"type"`
	RoomID  string          `json:"room_id"`
	Sender  string          `json:"sender"`
	EventID string          `json:"event_id"`
	Content json.RawMessage `json:"content"`
}

func (a *AppserviceAPI) receiveTransaction(w http.ResponseWriter, r *http.Request) {
	transactionID := r.PathValue("transaction_id")
	var transaction struct {
		Events []matrixEvent `json:"events"`
	}
	// Synapse adds fields over time (ephemeral, to-device), so this one decode
	// accepts fields it does not name.
	if err := json.NewDecoder(r.Body).Decode(&transaction); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	first, err := a.Store.FirstTimeForTransaction(transactionID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !first {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	for _, event := range transaction.Events {
		if event.Type != "m.room.message" || event.Sender != a.OperatorUserID {
			continue
		}
		var content struct {
			Msgtype string `json:"msgtype"`
			Body    string `json:"body"`
		}
		if err := json.Unmarshal(event.Content, &content); err != nil {
			log.Printf("event %s: content does not decode: %v", event.EventID, err)
			continue
		}
		if err := a.Bridge.QueueOperatorMessage(r.Context(), event.RoomID, event.EventID, content.Msgtype, content.Body); err != nil {
			// Forget the transaction so Synapse's retry gets another try.
			if forgetErr := a.Store.ForgetTransaction(transactionID); forgetErr != nil {
				log.Printf("forget transaction %s: %v", transactionID, forgetErr)
			}
			writeError(w, http.StatusInternalServerError, fmt.Errorf("event %s: %w", event.EventID, err))
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
