package harness

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestStartupWaitEndsOnlyForTheReturningMachine(t *testing.T) {
	registry := NewRunnerRegistry()
	connection := &RunnerConnection{MachineID: "m_laptop", MachineName: "laptop"}
	wait := registry.StartupRunnerWait(connection.MachineID)
	if wait == nil || wait != registry.StartupRunnerWait(connection.MachineID) {
		t.Fatal("expected one wait for the machine")
	}
	registry.registerUnlessOvertaken(&RunnerConnection{MachineID: "m_desktop", MachineName: "desktop"})
	select {
	case <-wait:
		t.Fatal("another machine ended the wait")
	default:
	}
	registry.registerUnlessOvertaken(connection)
	select {
	case <-wait:
	default:
		t.Fatal("registration did not end the wait")
	}
	if registry.StartupRunnerWait(connection.MachineID) != nil {
		t.Fatal("connected machine still waits")
	}
	registry.deregister(connection)
	if registry.StartupRunnerWait(connection.MachineID) != nil {
		t.Fatal("a later disconnect opened another startup wait")
	}
}

func TestStartupWaitExpiresFromServerStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry := NewRunnerRegistry()
		time.Sleep(runnerReturnMargin - time.Second)
		wait := registry.StartupRunnerWait("m_missing")
		if wait == nil {
			t.Fatal("no startup wait")
		}
		<-wait
		if elapsed := time.Since(registry.startedAt); elapsed != runnerReturnMargin {
			t.Fatalf("wait ended at %s", elapsed)
		}
		if registry.StartupRunnerWait("m_missing") != nil {
			t.Fatal("retry extended the startup window")
		}
	})
}
