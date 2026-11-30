package messagingroutes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/inprocesshttp"
)

// MultichatInProcessClient is an HTTP client whose every request multichat
// answers in this process, at inprocesshttp.BaseURL, with the paths it serves
// behind /messaging and no credential: who may call multichat was decided
// when the caller was built. timeout bounds each call, as the client over the
// network did.
func (routes *Routes) MultichatInProcessClient(timeout time.Duration) *http.Client {
	client := inprocesshttp.Client(routes.Messaging())
	client.Timeout = timeout
	return client
}

// ErrLoggedMessageNotFound is a message ref multichat's log does not hold.
var ErrLoggedMessageNotFound = errors.New("no such logged message")

// LoggedMessage is multichat's GET /message-log/{ref} in this process: the
// page holding one logged message (message_026563).
func (routes *Routes) LoggedMessage(ctx context.Context, reference string) (json.RawMessage, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, inprocesshttp.BaseURL+"/message-log/"+url.PathEscape(reference), nil)
	if err != nil {
		return nil, err
	}
	response, err := inprocesshttp.Client(routes.Messaging()).Do(request)
	if err != nil {
		return nil, fmt.Errorf("multichat, reading %s: %w", reference, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("multichat, reading %s: %w", reference, err)
	}
	switch response.StatusCode {
	case http.StatusOK:
		return json.RawMessage(body), nil
	case http.StatusNotFound:
		return nil, fmt.Errorf("%w: %s", ErrLoggedMessageNotFound, reference)
	}
	return nil, fmt.Errorf("multichat answered %d reading %s: %s", response.StatusCode, reference, strings.TrimSpace(string(body)))
}
