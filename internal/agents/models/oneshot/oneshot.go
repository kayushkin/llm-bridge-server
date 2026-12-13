package oneshot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge/msg"
)

// HandleInstanceOneShot runs a stateless single-turn LLM call against an
// instance's harness binary in -oneshot mode. The harness binary is expected
// to implement the -oneshot flag: read a msg.OneShotRequest JSON from stdin,
// emit a msg.OneShotResponse JSON on stdout, and exit. Binaries that don't
// implement -oneshot will exit non-zero and the error is surfaced verbatim.
//
// No session is created. No event is streamed. Use POST /sessions for those.
func (s *Service) HandleInstanceOneShot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	inst, err := s.HarnessStore().GetInstance(id)
	if err != nil {
		http.Error(w, "instance not found", http.StatusNotFound)
		return
	}
	if !inst.Enabled {
		http.Error(w, "instance disabled", http.StatusBadRequest)
		return
	}

	var req msg.OneShotRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Prompt == "" {
		http.Error(w, "prompt required", http.StatusBadRequest)
		return
	}

	raw, status, err := s.runOneShot(r.Context(), inst, req)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// runOneShot executes one stateless schema-forced call on an instance's harness
// and returns the harness's own bytes.
//
// Split out of the HTTP handler so callers INSIDE this server can use it
// without making an HTTP request to themselves. The signal classifier is the
// first: it used to call api.anthropic.com with a key resolved from
// auth-store, on every turn end, which is the single largest remaining drain on
// that key. Going through the harness puts it on the subscription login
// instead, and no credential passes through this code at all.
//
// The harness's bytes are returned untouched, including on failure: a harness
// that wrote a structured error explains itself better than anything this layer
// could invent about it.
func (s *Service) runOneShot(ctx context.Context, inst *msg.Instance, req msg.OneShotRequest) ([]byte, int, error) {
	h := inst.HarnessType
	binPath, ok := harness.Available(h)
	if !ok {
		return nil, http.StatusBadGateway,
			fmt.Errorf("harness binary not found: %s", msg.HarnessBinaryName(h))
	}

	// Resolve which credential is bound to this instance. We pass the id (not
	// the secret) through env, mirroring how Start does it — harnesses that
	// need it call auth-store themselves; harnesses that don't (e.g. inber,
	// which inherits its credential from the running inber-server's env)
	// just ignore it.
	credID, err := s.HarnessStore().FirstEnabledCredentialID(inst.ID)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}

	callCtx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()

	body, _ := json.Marshal(req)

	cmd := exec.CommandContext(callCtx, binPath, "-oneshot")
	cmd.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	if credID != "" {
		cmd.Env = append(cmd.Env, "LLMBRIDGE_CREDENTIAL_ID="+credID)
	}
	cmd.Stdin = bytes.NewReader(body)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if stdout.Len() > 0 {
			// The harness explained itself. Pass it through verbatim.
			return stdout.Bytes(), http.StatusBadGateway, nil
		}
		return nil, http.StatusBadGateway,
			fmt.Errorf("exec %s -oneshot: %v (stderr: %s)", binPath, err, stderr.String())
	}
	return stdout.Bytes(), http.StatusOK, nil
}
