package server

import (
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/filestorage/files"
	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
)

// sessionLogFileOwnerService is who the files taken out of session events
// belong to in file-store; a file's owner_ref is its session.
const sessionLogFileOwnerService = "session-log"

// sessionLogFiles keeps the images and PDFs session events carry in the
// file-store module in this process.
type sessionLogFiles struct{ fileStore *files.Server }

// SessionLogFileKeeper is where the session log keeps the files of its
// events, once EnableFiles has run.
func (s *Server) SessionLogFileKeeper() (sessionlogstore.FileKeeper, error) {
	module, err := s.fileStoreModuleForCalls()
	if err != nil {
		return nil, err
	}
	return sessionLogFiles{module}, nil
}

func (keeper sessionLogFiles) KeepFile(sessionID, sha256Hex, contentType string, content []byte) error {
	_, format, _ := strings.Cut(contentType, "/")
	return keeper.fileStore.PutOnce(content, sha256Hex, files.NewFile{
		Filename: sha256Hex + "." + format, ContentType: contentType,
		OwnerService: sessionLogFileOwnerService, OwnerRef: sessionID,
	})
}

func (keeper sessionLogFiles) ReadKeptFile(sha256Hex string) ([]byte, error) {
	return keeper.fileStore.ContentOfSHA256(sha256Hex)
}
