package main

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The test starts itself again as a host, which stands in for a wslhost.exe,
// and the host starts it again as a program for every line it reads.
const roleVariable = "DESKTOP_GUARD_TEST_ROLE"

func TestMain(m *testing.M) {
	switch os.Getenv(roleVariable) {
	case "host":
		for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
			program := thisProgramAs("program")
			if err := program.Start(); err != nil {
				log.Fatal(err)
			}
			fmt.Println(program.Process.Pid)
		}
	case "program":
		time.Sleep(20 * time.Second)
	default:
		os.Exit(m.Run())
	}
}

func thisProgramAs(role string) *exec.Cmd {
	path, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	command := exec.Command(path)
	command.Env = append(os.Environ(), roleVariable+"="+role)
	return command
}

type host struct {
	processID uint32
	input     io.Writer
	output    *bufio.Reader
}

func startHost(t *testing.T) host {
	t.Helper()
	command := thisProgramAs("host")
	// A guard may be following whoever runs this test. The host is new to it.
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		input.Close()
		command.Wait()
	})
	return host{processID: uint32(command.Process.Pid), input: input, output: bufio.NewReader(output)}
}

func (h host) startsAProgram(t *testing.T) uint32 {
	t.Helper()
	if _, err := fmt.Fprintln(h.input, "start"); err != nil {
		t.Fatal(err)
	}
	line, err := h.output.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	processID, err := strconv.ParseUint(strings.TrimSpace(line), 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	return uint32(processID)
}

// guardEnds does what Windows does as a guard ends: it closes its handles.
func guardEnds(jobs wslHostJobs) {
	for processID, job := range jobs {
		closeHandle(job)
		delete(jobs, processID)
	}
}

func TestAGuardThatStartsAgainStillFollowsWhatTheOneBeforeItDid(t *testing.T) {
	host := startHost(t)
	first := wslHostJobs{}
	if err := first.followHost(host.processID); err != nil {
		t.Fatal(err)
	}
	program := host.startsAProgram(t)
	guardEnds(first)

	second := wslHostJobs{}
	defer guardEnds(second)
	if err := second.followHost(host.processID); err != nil {
		t.Fatal(err)
	}
	processIDs, err := second.processIDs()
	if err != nil {
		t.Fatal(err)
	}
	// It is in no job of the second guard's own making.
	if !slices.Contains(processIDs, program) || !slices.Contains(processIDs, host.processID) {
		t.Fatalf("the second guard follows %v, want the host %d and its program %d", processIDs, host.processID, program)
	}
	described := refusals{}.describeAll(processIDs, describe)
	if len(described) != len(processIDs) {
		t.Errorf("described %+v of %v", described, processIDs)
	}

	running, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, program)
	if err != nil {
		t.Fatal(err)
	}
	defer closeHandle(running)
	if err := second.stop(program); err != nil {
		t.Fatal(err)
	}
	var exitCode uint32
	if _, err := windows.WaitForSingleObject(running, 5000); err != nil {
		t.Fatal(err)
	}
	if err := windows.GetExitCodeProcess(running, &exitCode); err != nil || exitCode != stoppedExitCode {
		t.Errorf("the program ended with %d (%v), want %d", exitCode, err, stoppedExitCode)
	}
}

func TestAHostThatHasEndedIsNoFault(t *testing.T) {
	const noSuchProcess = 3 // Windows' ids are multiples of four
	jobs := wslHostJobs{}
	if err := jobs.followHost(noSuchProcess); err != nil || len(jobs) != 0 {
		t.Errorf("following a host that has ended: %v, %v", err, jobs)
	}
}
