package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/harness/sessioncgroups"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

func sessionBeforeRunnerReturns(t *testing.T) (*Server, *store.Store, *msg.Machine, string) {
	t.Helper()
	srv, st, instanceID := testServerWithInstance(t, msg.HarnessMock)
	instance, err := srv.harnessStore.GetInstanceWithMachine(instanceID)
	if err != nil {
		t.Fatal(err)
	}
	machine := instance.Machine
	machine.Transport = msg.TransportRunner
	if err := srv.harnessStore.UpdateMachine(machine); err != nil {
		t.Fatal(err)
	}
	const sessionID = "br_remote_resume"
	if err := st.CreateSession(&store.Session{SessionID: sessionID, InstanceID: instanceID, Harness: msg.HarnessMock, State: string(msg.SessionIdle)}); err != nil {
		t.Fatal(err)
	}
	return srv, st, machine, sessionID
}

func returnRunner(t *testing.T, srv *Server, machine *msg.Machine, held ...runnerprotocol.RunnerHeldSession) *websocket.Conn {
	t.Helper()
	upgrader := websocket.Upgrader{}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		if err := srv.harness.Runners().AcceptRunner(r.Context(), socket, machine, "test"); err != nil {
			t.Log(err)
		}
	}))
	t.Cleanup(endpoint.Close)
	connection, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(endpoint.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := connection.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := connection.WriteJSON(runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgHello, Hello: &runnerprotocol.RunnerHello{OS: "linux", Arch: "amd64", ProtocolVersion: runnerprotocol.CurrentProtocolVersion, HeldSessions: held}}); err != nil {
		t.Fatal(err)
	}
	welcome := readRunnerFrame(t, connection, runnerprotocol.RunnerMsgWelcome)
	if len(welcome.Welcome.Adopt) != len(held) {
		t.Fatalf("unexpected adoption: %+v", welcome.Welcome.Adopt)
	}
	return connection
}

func readRunnerFrame(t *testing.T, connection *websocket.Conn, want runnerprotocol.RunnerMessageType) runnerprotocol.RunnerMessage {
	t.Helper()
	if err := connection.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var frame runnerprotocol.RunnerMessage
	if err := connection.ReadJSON(&frame); err != nil {
		t.Fatal(err)
	}
	if frame.Type != want {
		t.Fatalf("got %s, want %s", frame.Type, want)
	}
	return frame
}

func TestDeployReportWaitsForReturningRunner(t *testing.T) {
	for _, adopt := range []bool{false, true} {
		t.Run(map[bool]string{false: "spawn", true: "adopt"}[adopt], func(t *testing.T) {
			srv, st, machine, sessionID := sessionBeforeRunnerReturns(t)
			var held []runnerprotocol.RunnerHeldSession
			if adopt {
				const spawnID = "spawn_test"
				if err := st.RecordRunnerSpawn(sessionID, spawnID, machine.ID); err != nil {
					t.Fatal(err)
				}
				held = append(held, runnerprotocol.RunnerHeldSession{SessionID: sessionID, SpawnID: spawnID})
			}
			report := msg.WrapBridgeReport(msg.BridgeReportKindDeploy, "deploy succeeded")
			response := make(chan int, 1)
			go func() {
				status, body := srv.sessionActions.ServeInternally(http.MethodPost, "/sessions/"+sessionID+"/send", msg.SendMessageRequest{Message: report})
				if status != http.StatusOK {
					t.Errorf("send: %d %s", status, body)
				}
				response <- status
			}()
			select {
			case status := <-response:
				t.Fatalf("report returned %d before runner registration", status)
			case <-time.After(200 * time.Millisecond):
			}
			connection := returnRunner(t, srv, machine, held...)
			if !adopt {
				if spawn := readRunnerFrame(t, connection, runnerprotocol.RunnerMsgSpawn); spawn.SessionID != sessionID {
					t.Fatalf("wrong spawn %s", spawn.SessionID)
				}
			}
			frame := readRunnerFrame(t, connection, runnerprotocol.RunnerMsgStdin)
			var request harness.Request
			if err := json.Unmarshal([]byte(frame.Stdin.Data), &request); err != nil {
				t.Fatal(err)
			}
			var params harness.MessageParams
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			if frame.SessionID != sessionID || request.Method != "message" || params.Content != report {
				t.Fatal("wrong session or report")
			}
			if status := <-response; status != http.StatusOK {
				t.Fatalf("send status %d", status)
			}
			if entries := systemSubtypesAndUserMessages(t, st, sessionID); len(entries) != 1 || entries[0] != "user_message:"+report {
				t.Fatalf("got %v", entries)
			}
		})
	}
}

func TestRestartLeavesRemoteMessagesUnclaimedWhileLocalDeliveryProceeds(t *testing.T) {
	srv, st, machine, sessionID := sessionBeforeRunnerReturns(t)
	buildMockHarnessOnPath(t)
	local := &msg.Machine{ID: "m_local", Name: "local", Transport: msg.TransportLocal}
	if err := srv.harnessStore.CreateMachine(local); err != nil {
		t.Fatal(err)
	}
	instance := &msg.Instance{ID: "inst_local", MachineID: local.ID, HarnessType: msg.HarnessMock, Name: "local mock", Enabled: true}
	if err := srv.harnessStore.CreateInstance(instance); err != nil {
		t.Fatal(err)
	}
	localSession := postCreateSession(t, srv, autoStartRequest(instance.ID))
	t.Cleanup(func() {
		if err := srv.harness.KillAndWaitForCleanup(localSession.SessionID, 5*time.Second); err != nil {
			t.Error(err)
		}
	})
	for index, id := range []string{sessionID, localSession.SessionID, sessionID} {
		message := store.HeldMessage{HeldMessageID: fmt.Sprintf("held_%d", index), SessionID: id, Request: msg.SendMessageRequest{Message: fmt.Sprintf("message %d", index)}, Source: "send", HeldAt: time.Now()}
		if err := st.HoldMessage(message); err != nil {
			t.Fatal(err)
		}
	}
	srv.sessions.DeliverMessagesHeldBeforeRestart()
	waitForEvent(t, st, localSession.SessionID, msg.SystemSubtypeHeldMessageDelivered)
	pending, err := st.UnclaimedHeldMessages()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 || pending[0].SessionID != sessionID || pending[1].SessionID != sessionID {
		t.Fatalf("pending: %+v", pending)
	}
	connection := returnRunner(t, srv, machine)
	readRunnerFrame(t, connection, runnerprotocol.RunnerMsgSpawn)
	for _, want := range []string{"message 0", "message 2"} {
		frame := readRunnerFrame(t, connection, runnerprotocol.RunnerMsgStdin)
		if !strings.Contains(frame.Stdin.Data, want) {
			t.Fatalf("wanted %q, got %q", want, frame.Stdin.Data)
		}
	}
	waitForEvent(t, st, sessionID, msg.SystemSubtypeHeldMessageDelivered+":held_2")
}

func TestRestartResumesInterruptedTurnOnReturningRunner(t *testing.T) {
	srv, _, machine, sessionID := sessionBeforeRunnerReturns(t)
	const instruction = "continue the review"
	if _, err := srv.harness.BroadcastEvent(&msg.Event{Type: msg.EventUserMessage, BridgeSessionID: sessionID, Timestamp: time.Now(), Result: &msg.ResultEvent{Text: instruction}}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.harness.ForceSessionState(sessionID, msg.SessionRunning, msg.ReasonTurnStarted); err != nil {
		t.Fatal(err)
	}
	srv.sessions.ReconcileAndResume()
	// The listener opens after startup reconciliation. Let the resume
	// reach the start lock before the runner can dial in.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := srv.sessions.HarnessStartLockBySessionID.Load(sessionID); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no automatic start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	connection := returnRunner(t, srv, machine)
	readRunnerFrame(t, connection, runnerprotocol.RunnerMsgSpawn)
	message := readRunnerFrame(t, connection, runnerprotocol.RunnerMsgStdin)
	if !strings.Contains(message.Stdin.Data, instruction) {
		t.Fatalf("wrong replay: %s", message.Stdin.Data)
	}
}

func TestLocalSessionHostGetsTheLocalCommandAndSurvivesDeploy(t *testing.T) {
	srv, st, instanceID := testServerWithInstance(t, msg.HarnessMock)
	instance, err := srv.harnessStore.GetInstanceWithMachine(instanceID)
	if err != nil {
		t.Fatal(err)
	}
	registry := srv.harness.Runners()
	registry.SetLocalMachine(instance.Machine.ID)
	srv.harness.SetRunnerHoldPolicy(func() (bool, time.Duration) { return true, 30 * time.Minute })
	srv.harness.SetSessionCgroups(nil, func() sessioncgroups.Limits {
		return sessioncgroups.Limits{MaximumBytes: 1 << 30, SwapMaximumBytes: 100}
	})
	if registry.UsesHost(instance.Machine, msg.SessionModePTY) {
		t.Fatal("PTY should use its terminal")
	}
	if registry.LocalHostConnected() {
		t.Fatal("host reported connected too early")
	}
	connection := returnRunner(t, srv, instance.Machine)
	if !registry.LocalHostConnected() {
		t.Fatal("host did not register")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, msg.HarnessBinaryName(msg.HarnessMock))
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("LLMBRIDGE_SERVICE_TOKEN", "not-for-the-agent")
	const id = "br_hosted"
	session := &store.Session{SessionID: id, InstanceID: instanceID, Harness: msg.HarnessMock, WorkingDir: dir, State: string(msg.SessionIdle)}
	if err := st.CreateSession(session); err != nil {
		t.Fatal(err)
	}
	_, err = srv.harness.StartOnInstance(t.Context(), session, instance, "credential", []string{"SESSION_ONLY=test"})
	if err != nil {
		t.Fatal(err)
	}
	frame := readRunnerFrame(t, connection, runnerprotocol.RunnerMsgSpawn)
	spawn := frame.Spawn
	if spawn.SpawnID == "" || spawn.BinaryPath != binary || spawn.WorkingDir != dir || spawn.MemoryMaximumBytes != 1<<30 || spawn.SwapMaximumBytes != 100 {
		t.Fatal("wrong local spawn or limits")
	}
	for _, entry := range []string{"SESSION_ONLY=test", "LLM_BRIDGE_SESSION_ID=" + id, "LLMBRIDGE_CREDENTIAL_ID=credential"} {
		if !slices.Contains(spawn.Env, entry) {
			t.Errorf("missing %s", entry)
		}
	}
	if slices.Contains(spawn.Env, "LLMBRIDGE_SERVICE_TOKEN=not-for-the-agent") {
		t.Fatal("server secret in spawn")
	}
	if srv.harness.LocalProcessCount() != 1 || srv.harness.RestartWouldStopProcess(id) {
		t.Fatal("hosted local session miscounted")
	}
}

func TestRestartDoesNotSendASurvivingClaudeTimerTwice(t *testing.T) {
	srv, st, machine, id := sessionBeforeRunnerReturns(t)
	const spawnID = "spawn_wakeup"
	if err := st.RecordRunnerSpawn(id, spawnID, machine.ID); err != nil {
		t.Fatal(err)
	}
	storeScheduledWakeup(t, st, id, "timer", time.Now().Add(-time.Second))
	srv.sessions.RedeliverWakeupsLostInRestart()
	connection := returnRunner(t, srv, machine, runnerprotocol.RunnerHeldSession{SessionID: id, SpawnID: spawnID})
	if !srv.harness.HasRunnerSpawn(id, spawnID) {
		t.Fatal("did not take process back")
	}
	if err := connection.SetReadDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var frame runnerprotocol.RunnerMessage
	err := connection.ReadJSON(&frame)
	if !os.IsTimeout(err) {
		t.Fatalf("expected no repeated prompt, got frame %s, err %v", frame.Type, err)
	}
}
