package files

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"time"
)

// The calls a module in the same process makes, with no request between. The
// routes answer through the same methods, so a refusal is the same whichever
// way the file came.

// Refusal is file-store saying no to a file, with the status its route
// answers and the message it gives.
type Refusal struct {
	Status  int
	Message string
}

func (refusal *Refusal) Error() string { return refusal.Message }

// Write answers the refusal as the routes do: its status and Body.
func (refusal *Refusal) Write(w http.ResponseWriter) {
	writeError(w, refusal.Status, refusal.Message)
}

// Body is the refusal's answer body as the routes write it:
// {"error": message} and a newline.
func (refusal *Refusal) Body() []byte {
	encoded, err := json.Marshal(map[string]string{"error": refusal.Message})
	if err != nil {
		panic(fmt.Sprintf("a string map always encodes: %v", err))
	}
	return append(encoded, '\n')
}

// writeAcceptError answers a refusal with its own status and any other
// failure as 500.
func writeAcceptError(w http.ResponseWriter, err error) {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		refusal.Write(w)
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

// CurrentLimits is the size limit and inline list in force now (GET /limits).
func (s *Server) CurrentLimits() Limits {
	return s.limits()
}

// Accept checks a new file and keeps it, as POST /files does. contentType is
// the declared Content-Type, parsed here; declaredLength is the content's
// length when the caller knows it, else -1, and a length over the limit is
// refused before a byte is read. A file the checks refuse is a *Refusal
// (400 or 413); any other error is the store failing.
func (s *Server) Accept(content io.Reader, declaredLength int64, contentType string, file NewFile) (*File, error) {
	if err := validateFilename(file.Filename); err != nil {
		return nil, &Refusal{http.StatusBadRequest, err.Error()}
	}
	for _, owner := range []struct{ field, value string }{{"owner_service", file.OwnerService}, {"owner_ref", file.OwnerRef}} {
		if err := validateOwnerLabel(owner.field, owner.value); err != nil {
			return nil, &Refusal{http.StatusBadRequest, err.Error()}
		}
	}
	if file.UploadedByPrincipalID != "" && !principalIDShape.MatchString(file.UploadedByPrincipalID) {
		return nil, &Refusal{http.StatusBadRequest, fmt.Sprintf("uploaded_by_principal_id %q is not a principal-store id (principal_000001)", file.UploadedByPrincipalID)}
	}
	// The declared type is part of the record and decides how the file may be
	// served, so it is not guessed when it is missing.
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, &Refusal{http.StatusBadRequest, "Content-Type must say what the file is (application/octet-stream when nothing better is known): " + err.Error()}
	}
	file.ContentType = mediaType

	limits := s.limits()
	if declaredLength > limits.MaximumFileBytes {
		return nil, &Refusal{http.StatusRequestEntityTooLarge, fmt.Sprintf("the file is %d bytes and the limit is %d (GET /limits)", declaredLength, limits.MaximumFileBytes)}
	}
	stored, err := s.store.Put(content, limits.MaximumFileBytes, file)
	switch {
	case errors.Is(err, ErrFileTooLarge):
		return nil, &Refusal{http.StatusRequestEntityTooLarge, err.Error() + " (GET /limits)"}
	case errors.Is(err, ErrEmptyFile):
		return nil, &Refusal{http.StatusBadRequest, "the file is empty"}
	case err != nil:
		return nil, err
	}
	return stored, nil
}

// ContentRequest is a GET for a file's bytes that carries only the reader's
// Range and conditional headers, for a route that relays the answer
// (ServeContentOf, ServeLiveFile) after its own check of who may read the file.
// Nothing else the reader sent changes the answer.
func ContentRequest(reader *http.Request) *http.Request {
	request, err := http.NewRequestWithContext(reader.Context(), http.MethodGet, "/", nil)
	if err != nil {
		panic(fmt.Sprintf("a GET of / always builds: %v", err))
	}
	for _, name := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		if value := reader.Header.Get(name); value != "" {
			request.Header.Set(name, value)
		}
	}
	return request
}

// ServeContentOf answers r with a live file's bytes, as
// GET /files/{id}/content?inline=<inline> does: 404 for a file this store
// does not hold or has deleted, 400 for an inline that is not true or false,
// and Range and the conditional headers r carries honored.
//
// Every answer is a download unless inline is "true" AND the file's declared
// type is one this store serves for display. Whatever the answer, the browser
// is told not to sniff the type and to run nothing: a person's upload shown
// from the dashboard's origin must never execute as it.
func (s *Server) ServeContentOf(w http.ResponseWriter, r *http.Request, id, inline string) {
	file, err := s.LiveFile(id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.ServeLiveFile(w, r, file, inline)
}

// LiveFile is the record of a file this store holds and has not deleted, or
// ErrNotFound.
func (s *Server) LiveFile(id string) (*File, error) {
	return s.store.Get(id, false)
}

// ServeLiveFile answers r with the bytes of file, a record LiveFile read, as
// ServeContentOf does once it has found it.
func (s *Server) ServeLiveFile(w http.ResponseWriter, r *http.Request, file *File, inline string) {
	served := false
	switch inline {
	case "", "false":
	case "true":
		for _, allowed := range s.limits().InlineContentTypes {
			if allowed == file.ContentType {
				served = true
			}
		}
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("inline must be true or false, got %q", inline))
		return
	}
	blob, err := s.store.OpenContent(file)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer blob.Close()

	header := w.Header()
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	// A download is kept nowhere. What a page shows, the browser may keep, and
	// must ask about each time it shows it (no-cache): the request goes through
	// the caller's own check of who may see the file, and is answered 304 with
	// no bytes while the ETag still names them.
	caching := "private, no-store"
	header.Set("ETag", `"`+file.SHA256+`"`)
	disposition := "attachment"
	header.Set("Content-Type", "application/octet-stream")
	if served {
		caching = "private, no-cache"
		disposition = "inline"
		header.Set("Content-Type", file.ContentType)
	}
	header.Set("Cache-Control", caching)
	header.Set("Content-Disposition", disposition+"; filename*=UTF-8''"+url.PathEscape(file.Filename))
	http.ServeContent(w, r, "", time.Unix(file.CreatedAt, 0), blob)
}

// OpenLiveContent opens a live file's bytes for reading in this process. A
// file this store does not hold, or has deleted, is ErrNotFound. The caller
// closes the file.
func (s *Server) OpenLiveContent(id string) (*File, *os.File, error) {
	file, err := s.LiveFile(id)
	if err != nil {
		return nil, nil, err
	}
	blob, err := s.store.OpenContent(file)
	if err != nil {
		return nil, nil, err
	}
	return file, blob, nil
}

// PutOnce keeps bytes a module of this server holds, once for each owner
// (Store.PutOnce). The upload limit is for uploads and does not apply.
func (s *Server) PutOnce(content []byte, sha256Hex string, file NewFile) error {
	return s.store.PutOnce(content, sha256Hex, file)
}

// ContentOfSHA256 is the bytes stored under a SHA-256 (Store.ContentOfSHA256).
func (s *Server) ContentOfSHA256(sha256Hex string) ([]byte, error) {
	return s.store.ContentOfSHA256(sha256Hex)
}

// LinkContent gives a live file's bytes a read-only name at destination, at no
// cost in space on the same disk (Store.LinkContent).
func (s *Server) LinkContent(file *File, destination string) error {
	return s.store.LinkContent(file, destination)
}

// ListFiles is the files filter names, as GET /files lists them. A limit
// outside 1 to the most a page holds is a *Refusal.
func (s *Server) ListFiles(filter Filter) ([]*File, error) {
	if filter.Limit < 1 || filter.Limit > maximumListLimit {
		return nil, &Refusal{http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", maximumListLimit)}
	}
	return s.store.List(filter)
}

// MaximumFilesListed is the most files one ListFiles answers.
const MaximumFilesListed = maximumListLimit

// DeleteFile deletes a file reversibly, as DELETE /files/{id} does. An unknown
// file is ErrNotFound.
func (s *Server) DeleteFile(id string) error {
	return s.store.Delete(id)
}

// PurgeFile destroys a file's row and, when no other row names them, its
// bytes, as DELETE /files/{id}?hard=true does. An unknown file is ErrNotFound.
func (s *Server) PurgeFile(id string) error {
	return s.store.Purge(id)
}
