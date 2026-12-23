package harness

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
)

// A runner that gets no Welcome in time closes its connection and dials again.
// The server may still be working on the first Hello then, so it has two
// accepts for one machine at once, and the first can finish last. Only the
// later one has a runner at the other end.

// dialWithoutWaitingForTheWelcome says Hello as the test machine and returns
// at once. acceptEnded gives what the accept returned when the server is done
// with the connection, which may be after the test.
func dialWithoutWaitingForTheWelcome(t *testing.T, registry *RunnerRegistry, hostname string, held ...runnerprotocol.RunnerHeldSession) (runner *standInRunner, acceptEnded <-chan error) {
	t.Helper()
	ended := make(chan error, 1)
	upgrader := websocket.Upgrader{}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connection, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			ended <- fmt.Errorf("upgrade: %w", err)
			return
		}
		ended <- registry.AcceptRunner(r.Context(), connection, testRunnerMachine, "test-server")
	}))
	t.Cleanup(endpoint.Close)

	connection, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(endpoint.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close() })
	runner = &standInRunner{t: t, connection: connection}
	runner.send(&runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgHello, Hello: &runnerprotocol.RunnerHello{
		Hostname: hostname, OS: "linux", Arch: "amd64", ProtocolVersion: runnerprotocol.CurrentProtocolVersion, HeldSessions: held,
	}})
	return runner, ended
}

func waitUntilClosed(t *testing.T, what string, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting until %s", what)
	}
}

func waitUntilTheOlderAcceptGivesWay(t *testing.T, acceptEnded <-chan error) {
	t.Helper()
	select {
	case err := <-acceptEnded:
		if !errors.Is(err, errRunnerAcceptOvertaken) {
			t.Errorf("the older accept ended with %v, want %v", err, errRunnerAcceptOvertaken)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the older accept did not end, though a later one had overtaken it")
	}
}

func TestAnAcceptThatFinishesAfterALaterOneNeverReplacesItsConnection(t *testing.T) {
	for _, tc := range []struct {
		name         string
		runnerHungUp bool
	}{
		{"its runner has hung up", true},
		{"its socket is still open", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := NewRunnerRegistry()
			olderIsSettlingSessions := make(chan struct{})
			newerIsConnected := make(chan struct{})
			registry.SetHeldSessionsHandler(func(connection *RunnerConnection, _ []runnerprotocol.RunnerHeldSession) []runnerprotocol.RunnerAdoptSession {
				if connection.Hello.Hostname == "older" {
					close(olderIsSettlingSessions)
					<-newerIsConnected
				}
				return nil
			})

			older, olderAcceptEnded := dialWithoutWaitingForTheWelcome(t, registry, "older")
			waitUntilClosed(t, "the older accept is settling held sessions", olderIsSettlingSessions)
			if tc.runnerHungUp {
				older.connection.Close()
			}

			newer, _ := dialWithoutWaitingForTheWelcome(t, registry, "newer")
			newer.read(runnerprotocol.RunnerMsgWelcome)
			waitUntilTrue(t, "the newer connection is registered", func() bool { return registry.Get(testRunnerMachine.Name) != nil })
			live := registry.Get(testRunnerMachine.Name)

			close(newerIsConnected)
			waitUntilTheOlderAcceptGivesWay(t, olderAcceptEnded)

			if registered := registry.Get(testRunnerMachine.Name); registered != live {
				t.Fatalf("after the older accept ended the machine's connection is %+v, want the newer one, which is still open", registered)
			}
			if since, absent := registry.MachineHasNoRunnerSince(testRunnerMachine.ID); absent {
				t.Errorf("the machine is said to have no runner since %s", since)
			}
			if err := live.Send(&runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgPing}); err != nil {
				t.Fatalf("sending on the newer connection: %v", err)
			}
			newer.read(runnerprotocol.RunnerMsgPing)
		})
	}
}

// The older accept says what the runner held when it dialed the first time.
// By the time the server looks at that, the newer connection has the session
// and has stored more of it.
func TestAnAcceptThatFinishesAfterALaterOneLeavesItsSessionsAlone(t *testing.T) {
	const sessionID = "br_taken_back_by_the_newer"
	st := storeForRunnerTests(t)
	manager := managerOver(t, st)
	manager.SetRunnerHoldPolicy(func() (bool, time.Duration) { return true, 30 * time.Minute })

	firstConnection := connectStandInRunner(t, manager, runnerprotocol.CurrentProtocolVersion)
	spawn := startSessionOnRunner(t, manager, firstConnection, sessionID)
	for sequence := uint64(1); sequence <= 3; sequence++ {
		firstConnection.sendLine(sessionID, spawn.SpawnID, sequence, fmt.Sprintf("line %d", sequence))
	}
	firstConnection.readAcknowledgementThrough(spawn.SpawnID, 3)

	olderIsSettlingSessions := make(chan struct{})
	newerHasTheSession := make(chan struct{})
	manager.Runners().SetHeldSessionsHandler(func(connection *RunnerConnection, held []runnerprotocol.RunnerHeldSession) []runnerprotocol.RunnerAdoptSession {
		if connection.Hello.Hostname == "older" {
			close(olderIsSettlingSessions)
			<-newerHasTheSession
		}
		return manager.adoptHeldRunnerSessions(connection, held)
	})

	held := runnerprotocol.RunnerHeldSession{SessionID: sessionID, SpawnID: spawn.SpawnID, LastSequence: 3}
	older, olderAcceptEnded := dialWithoutWaitingForTheWelcome(t, manager.Runners(), "older", held)
	waitUntilClosed(t, "the older accept is settling held sessions", olderIsSettlingSessions)
	older.connection.Close()

	newer, _ := dialWithoutWaitingForTheWelcome(t, manager.Runners(), "newer", held)
	if welcome := newer.read(runnerprotocol.RunnerMsgWelcome).Welcome; len(welcome.Adopt) != 1 {
		t.Fatalf("the newer connection's Welcome adopts %+v, want the one held session", welcome.Adopt)
	}
	newer.sendLine(sessionID, spawn.SpawnID, 4, "line 4")
	newer.sendLine(sessionID, spawn.SpawnID, 5, "line 5")
	newer.readAcknowledgementThrough(spawn.SpawnID, 5)

	close(newerHasTheSession)
	waitUntilTheOlderAcceptGivesWay(t, olderAcceptEnded)

	recorded, err := st.RunnerSpawnOfSession(sessionID)
	if err != nil || recorded == nil || recorded.Ended {
		t.Errorf("after the older accept ended the spawn is recorded as %+v (err %v), want it open: its process runs on the newer connection", recorded, err)
	}
	if err := manager.Send(sessionID, "are you still there", nil); err != nil {
		t.Fatalf("sending to the session: %v", err)
	}
	if stdin := newer.read(runnerprotocol.RunnerMsgStdin); !strings.Contains(stdin.Stdin.Data, "are you still there") {
		t.Fatalf("the newer connection was sent %+v", stdin)
	}
	newer.sendLine(sessionID, spawn.SpawnID, 6, "line 6")
	newer.readAcknowledgementThrough(spawn.SpawnID, 6)
	if lines := storedTestLines(t, st, sessionID); fmt.Sprint(lines) != "[line 1 line 2 line 3 line 4 line 5 line 6]" {
		t.Errorf("the session holds %v; want each of line 1 to line 6 once, in order", lines)
	}
}

// The other order: the older accept took the session back before the runner
// dialed again. It has to let go of it for the newer one.
func TestAnOvertakenAcceptHandsTheSessionItTookBackToTheLaterOne(t *testing.T) {
	const sessionID = "br_taken_back_by_the_older"
	st := storeForRunnerTests(t)
	manager := managerOver(t, st)
	manager.SetRunnerHoldPolicy(func() (bool, time.Duration) { return true, 30 * time.Minute })

	firstConnection := connectStandInRunner(t, manager, runnerprotocol.CurrentProtocolVersion)
	spawn := startSessionOnRunner(t, manager, firstConnection, sessionID)
	firstConnection.sendLine(sessionID, spawn.SpawnID, 1, "line 1")
	firstConnection.readAcknowledgementThrough(spawn.SpawnID, 1)

	olderHasTheSession := make(chan struct{})
	manager.Runners().SetHeldSessionsHandler(func(connection *RunnerConnection, held []runnerprotocol.RunnerHeldSession) []runnerprotocol.RunnerAdoptSession {
		adopt := manager.adoptHeldRunnerSessions(connection, held)
		if connection.Hello.Hostname == "older" {
			if len(adopt) != 1 {
				t.Errorf("the older accept took back %+v, want the one held session", adopt)
			}
			close(olderHasTheSession)
			<-connection.overtaken
		}
		return adopt
	})

	held := runnerprotocol.RunnerHeldSession{SessionID: sessionID, SpawnID: spawn.SpawnID, LastSequence: 1}
	older, olderAcceptEnded := dialWithoutWaitingForTheWelcome(t, manager.Runners(), "older", held)
	waitUntilClosed(t, "the older accept has taken the session back", olderHasTheSession)
	older.connection.Close()

	newer, _ := dialWithoutWaitingForTheWelcome(t, manager.Runners(), "newer", held)
	if welcome := newer.read(runnerprotocol.RunnerMsgWelcome).Welcome; len(welcome.Adopt) != 1 {
		t.Fatalf("the newer connection's Welcome adopts %+v, want the one held session", welcome.Adopt)
	}
	waitUntilTheOlderAcceptGivesWay(t, olderAcceptEnded)
	newer.sendLine(sessionID, spawn.SpawnID, 2, "line 2")
	newer.readAcknowledgementThrough(spawn.SpawnID, 2)
	if err := manager.Send(sessionID, "are you still there", nil); err != nil {
		t.Fatalf("sending to the session: %v", err)
	}
	newer.read(runnerprotocol.RunnerMsgStdin)
}

// One session whose old handle never finishes its teardown must not cost the
// machine its connection, and neither must several.
func TestARunnerIsWelcomedInTimeWhenItsSessionsCannotBeTakenBack(t *testing.T) {
	t.Parallel() // waits out the real adoption wait
	st := storeForRunnerTests(t)
	manager := managerOver(t, st)
	manager.SetRunnerHoldPolicy(func() (bool, time.Duration) { return true, 30 * time.Minute })

	firstConnection := connectStandInRunner(t, manager, runnerprotocol.CurrentProtocolVersion)
	var held []runnerprotocol.RunnerHeldSession
	for _, sessionID := range []string{"br_stuck_one", "br_stuck_two"} {
		spawn := startSessionOnRunner(t, manager, firstConnection, sessionID)
		held = append(held, runnerprotocol.RunnerHeldSession{SessionID: sessionID, SpawnID: spawn.SpawnID})
	}
	firstConnection.connection.Close()
	for _, spawn := range held {
		waitUntilTrue(t, "the first connection's handles are gone", func() bool { return !manager.HasProcessOrCleanup(spawn.SessionID) })
		manager.mu.Lock()
		manager.trackProcessCleanupLocked(spawn.SessionID) // a teardown nothing ever finishes
		manager.mu.Unlock()
	}

	saidHello := time.Now()
	runner, _ := dialWithoutWaitingForTheWelcome(t, manager.Runners(), "returning", held...)
	welcome := runner.read(runnerprotocol.RunnerMsgWelcome).Welcome
	if waited := time.Since(saidHello); waited >= runnerprotocol.WelcomeTimeout {
		t.Errorf("the Welcome took %s, and a runner gives up after %s", waited, runnerprotocol.WelcomeTimeout)
	}
	if len(welcome.Adopt) != 0 {
		t.Errorf("the Welcome adopts %+v, though neither session's old handle is gone", welcome.Adopt)
	}
}
