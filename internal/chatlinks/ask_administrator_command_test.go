package chatlinks

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The command an account chat's reply is told to run sends the question, as
// the reply's own session, to the route that reads the chat from the calling
// session, and tells the reply in words what happened and what to do next.
func TestAskAdministratorCommandAsksByTheRepliesOwnRoute(t *testing.T) {
	for _, program := range []string{"bash", "jq", "curl"} {
		if _, err := exec.LookPath(program); err != nil {
			t.Skipf("%s is not installed, and the command needs it", program)
		}
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", AskAdministratorCommand))
	if err != nil {
		t.Fatal(err)
	}
	type call struct {
		method, path, authorization, contentType string
		body                                     administratorQuestionRequest
	}
	var calls []call
	status, answer := http.StatusCreated, `{"signal":{"id":"sig_TEST"},"administrator_message_queued":true,"already_asked":false}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received := call{method: r.Method, path: r.URL.Path, authorization: r.Header.Get("Authorization"), contentType: r.Header.Get("Content-Type")}
		raw, _ := io.ReadAll(r.Body)
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&received.body); err != nil {
			t.Errorf("the command's body %s is not the route's: %v", raw, err)
		}
		calls = append(calls, received)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
	defer server.Close()
	run := func(environment []string, arguments ...string) (string, error) {
		t.Helper()
		command := exec.Command("bash", append([]string{script}, arguments...)...)
		command.Env = append([]string{"PATH=" + os.Getenv("PATH")}, environment...)
		output, err := command.CombinedOutput()
		return string(output), err
	}
	asReply := []string{"LLM_BRIDGE_GATEWAY_URL=" + server.URL, "LLM_BRIDGE_PRINCIPAL_TOKEN=token-of-the-reply"}

	output, err := run(asReply, `May Carol add the "helper" bot?`, "--detail", "She runs the server.\nTwo lines.", "--option", "Yes", "--option", "No, not yet")
	if err != nil {
		t.Fatalf("the command failed: %v\n%s", err, output)
	}
	if len(calls) != 1 {
		t.Fatalf("%d calls, want 1", len(calls))
	}
	if got := calls[0]; got.method != http.MethodPost || got.path != "/account-chat-replies/administrator-questions" ||
		got.authorization != "Bearer token-of-the-reply" || got.contentType != "application/json" ||
		got.body.Question != `May Carol add the "helper" bot?` || got.body.Detail != "She runs the server.\nTwo lines." ||
		strings.Join(got.body.Options, "|") != "Yes|No, not yet" {
		t.Fatalf("the call: %+v", got)
	}
	if !strings.Contains(output, "Asked (sig_TEST)") || !strings.Contains(output, "end the reply") {
		t.Fatalf("what the reply was told: %s", output)
	}

	// A question alone is enough.
	if output, err := run(asReply, "May Carol rename the bot?"); err != nil || calls[1].body.Question != "May Carol rename the bot?" || calls[1].body.Detail != "" || len(calls[1].body.Options) != 0 {
		t.Fatalf("a question alone: %+v %v\n%s", calls[1], err, output)
	}
	// The same open question again says nothing new was sent.
	answer = `{"signal":{"id":"sig_TEST"},"administrator_message_queued":false,"already_asked":true}`
	status = http.StatusOK
	if output, err := run(asReply, "May Carol rename the bot?"); err != nil || !strings.Contains(output, "already holds that question") {
		t.Fatalf("asking again: %v\n%s", err, output)
	}
	// A refusal fails the command with the server's own words.
	status, answer = http.StatusForbidden, `{"error":{"code":"account_chat_reply_required","message":"session br_1 is not the reply of an account chat"}}`
	if output, err := run(asReply, "May Carol rename the bot?"); err == nil || !strings.Contains(output, "not asked") || !strings.Contains(output, "account_chat_reply_required") {
		t.Fatalf("a refusal: %v\n%s", err, output)
	}
	// Nothing is sent without a question, with an unknown flag, or outside a
	// session that runs as a principal.
	sent := len(calls)
	for name, refused := range map[string]struct {
		environment []string
		arguments   []string
	}{
		"no question":         {asReply, nil},
		"a flag first":        {asReply, []string{"--detail", "x"}},
		"an unknown flag":     {asReply, []string{"A question?", "--urgent", "yes"}},
		"a flag with no text": {asReply, []string{"A question?", "--detail"}},
		"no principal token":  {[]string{"LLM_BRIDGE_GATEWAY_URL=" + server.URL}, []string{"A question?"}},
	} {
		if output, err := run(refused.environment, refused.arguments...); err == nil {
			t.Errorf("%s: the command succeeded: %s", name, output)
		}
	}
	if len(calls) != sent {
		t.Fatalf("a refused command called the server: %+v", calls[sent:])
	}
}
