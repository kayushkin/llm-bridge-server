// llm-bridge-desktop-guard keeps a Windows machine usable while agents in WSL
// start Windows programs on it. .wslconfig limits what Linux may use, but a
// Windows program started from WSL runs outside that limit: one test program
// reserved 41 GB on a 32 GB machine and the owner's own programs crashed.
//
//	llm-bridge-desktop-guard [-maximum-percent 90]
//	llm-bridge-desktop-guard -version
//
// When more than that share of the machine's memory is in use, or of what
// Windows can give out (memory plus page file), it stops the largest program
// that was started from WSL's background services, and prints which and why.
// The program ends with exit code 137. It never stops anything else: not what
// the owner started from the desktop or from a WSL terminal, and not WSL.
//
// The same programs run below normal priority, so whatever the owner is using
// gets the processor first. When nothing else wants it they lose nothing.
//
// Every such program is a descendant of a wslhost.exe, so the guard puts each
// wslhost.exe in a job object, which Windows then extends to all it starts from
// then on. The job carries no limit of its own; it only says who is who. It has
// a name, by which a guard that starts again finds it, so that a restart loses
// sight of nothing. What a host started before any guard ran is not followed.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Version is set at build time (-ldflags "-X main.Version=…").
var Version = "devel"

const (
	// A reading costs next to nothing, and a program can reserve 18 GB in a second.
	readingInterval = 250 * time.Millisecond
	// How often to look for a wslhost.exe that is not in the job yet.
	hostSearchInterval = 5 * time.Second
	// What a shell reports for a program the kernel killed for memory.
	stoppedExitCode = 137
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetProcessMemoryInfo = kernel32.NewProc("K32GetProcessMemoryInfo")
	procIsProcessInJob       = kernel32.NewProc("IsProcessInJob")
)

func main() {
	maximumPercent := flag.Float64("maximum-percent", 90, "stop a program when more than this share of memory is in use")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *version {
		fmt.Println(Version)
		return
	}
	log.SetFlags(0) // the journal it is started from adds the time
	log.SetOutput(os.Stdout)
	if *maximumPercent < 50 || *maximumPercent > 99 {
		log.Fatalf("-maximum-percent %g: want 50 to 99", *maximumPercent)
	}
	log.Fatal(guard(&limiter{maximumPercent: *maximumPercent}))
}

// guard runs until something fails, and returns what did.
func guard(limit *limiter) error {
	// It has to run when nothing else gets a turn, and was itself started from
	// WSL, so without this it would run below normal too.
	if err := windows.SetPriorityClass(windows.CurrentProcess(), windows.HIGH_PRIORITY_CLASS); err != nil {
		return fmt.Errorf("raise the guard's priority: %w", err)
	}
	jobs, notFollowed, refusals := wslHostJobs{}, map[uint32]bool{}, refusals{}
	log.Printf("guarding: a program started from WSL is stopped when over %.0f%% of memory is in use", limit.maximumPercent)
	var searched time.Time
	nothingToStop := false
	for ; ; time.Sleep(readingInterval) {
		if time.Since(searched) >= hostSearchInterval {
			if err := jobs.follow(notFollowed); err != nil {
				return err
			}
			searched = time.Now()
		}
		reading, err := readMemory()
		if err != nil {
			return err
		}
		reason, measure, stop := limit.over(time.Now(), reading)
		if !stop {
			nothingToStop = false
			continue
		}
		processIDs, err := jobs.processIDs()
		if err != nil {
			return err
		}
		programs := refusals.describeAll(processIDs, describe)
		chosen, found := largest(programs, measure)
		if !found {
			if !nothingToStop {
				log.Printf("%s, but no program started from WSL holds 1 GB or more", reason)
			}
			nothingToStop = true
			continue
		}
		if err := jobs.stop(chosen.processID); err != nil {
			// The next largest takes its place at the next reading.
			refusals.toStop(chosen, err)
			continue
		}
		log.Printf("stopped %s (process %d), which held %.1f GB of memory and had reserved %.1f GB: %s",
			chosen.name, chosen.processID, float64(chosen.resident)/gibibyte, float64(chosen.reserved)/gibibyte, reason)
		limit.startAgain()
	}
}

// wslHostJobs is the job of each wslhost.exe, by its process id. Each has its
// own, because some may be in jobs of other programs, and Windows lets no job
// mix those with the ones that are not.
type wslHostJobs map[uint32]windows.Handle

// follow gives every wslhost.exe that has none a job, and closes the jobs
// that have no program left. WSL starts new hosts and ends old ones. A host
// Windows will not put in a job, as when it is in too many already, is tried
// again each time and mentioned once: the others still need the guard.
func (jobs wslHostJobs) follow(notFollowed map[uint32]bool) error {
	for host, job := range jobs {
		processIDs, err := processIDsIn(job)
		if err != nil {
			return err
		}
		if len(processIDs) == 0 {
			delete(jobs, host)
			closeHandle(job)
		}
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return fmt.Errorf("list processes: %w", err)
	}
	defer closeHandle(snapshot)
	hosts := map[uint32]bool{}
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if windows.UTF16ToString(entry.ExeFile[:]) != "wslhost.exe" {
			continue
		}
		hosts[entry.ProcessID] = true
		if err := jobs.followHost(entry.ProcessID); err == nil {
			delete(notFollowed, entry.ProcessID)
		} else if !notFollowed[entry.ProcessID] {
			log.Printf("NOT following what wslhost.exe (process %d) starts, which can use all memory: %v", entry.ProcessID, err)
			notFollowed[entry.ProcessID] = true
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return fmt.Errorf("list processes: %w", err)
	}
	for processID := range notFollowed {
		if !hosts[processID] {
			delete(notFollowed, processID) // Windows gives the id to another program
		}
	}
	return nil
}

func (jobs wslHostJobs) followHost(processID uint32) error {
	host, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_DUP_HANDLE|
		windows.PROCESS_SET_INFORMATION|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, processID)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil // it has ended since the list was made
	}
	if err != nil {
		return err
	}
	defer closeHandle(host)
	followed, err := jobs.contain(host)
	if err != nil || followed {
		return err
	}
	// Windows gives a program the priority of the one that starts it when that
	// is below normal, so this reaches all the host starts from now on.
	if err := windows.SetPriorityClass(host, windows.BELOW_NORMAL_PRIORITY_CLASS); err != nil {
		return fmt.Errorf("lower its priority: %w", err)
	}
	job, followedBefore, err := jobOf(host, processID)
	if err != nil {
		return err
	}
	// Windows gave this host the id of one that ended with programs still running.
	if former, reused := jobs[processID]; reused {
		log.Printf("process id %d went to a new wslhost.exe; no longer following what the old one started", processID)
		closeHandle(former)
	}
	jobs[processID] = job
	if followedBefore {
		log.Printf("still following what wslhost.exe (process %d) starts", processID)
	} else {
		log.Printf("following what wslhost.exe (process %d) starts", processID)
	}
	return nil
}

// jobOf is the job of a host: the one a guard before this one put it in, or
// else a new one with the host in it.
func jobOf(host windows.Handle, processID uint32) (job windows.Handle, followedBefore bool, err error) {
	name, err := jobName(host, processID)
	if err != nil {
		return 0, false, err
	}
	if job, err = openOrMakeJob(name); err != nil {
		return 0, false, err
	}
	if followedBefore, err = inJob(host, job); err == nil && !followedBefore {
		if err = keepJobNamed(job, host); err == nil {
			if err = windows.AssignProcessToJobObject(job, host); err != nil {
				err = fmt.Errorf("put it in a job: %w", err)
			}
		}
	}
	if err != nil {
		closeHandle(job)
		return 0, false, err
	}
	return job, followedBefore, nil
}

// jobName is a name only this host can have: Windows gives a process id out
// again, but not with the same time of its start.
func jobName(host windows.Handle, processID uint32) (string, error) {
	var started, ended, inKernel, inProgram windows.Filetime
	if err := windows.GetProcessTimes(host, &started, &ended, &inKernel, &inProgram); err != nil {
		return "", fmt.Errorf("read when it started: %w", err)
	}
	return fmt.Sprintf("llm-bridge-desktop-guard-%d-%d", processID, started.Nanoseconds()), nil
}

// keepJobNamed gives the host a handle to its own job. Windows forgets the name
// of a job as its last handle closes, though programs are still in it, and
// closes the guard's as the guard ends. This one it closes as the host ends.
func keepJobNamed(job, host windows.Handle) error {
	const jobObjectQuery = 0x0004
	var inHost windows.Handle // a number that means something only in the host
	if err := windows.DuplicateHandle(windows.CurrentProcess(), job, host, &inHost, jobObjectQuery, false, 0); err != nil {
		return fmt.Errorf("give it a handle to its job: %w", err)
	}
	return nil
}

// contain says whether a process is in one of the jobs.
func (jobs wslHostJobs) contain(process windows.Handle) (bool, error) {
	for _, job := range jobs {
		if contained, err := inJob(process, job); err != nil || contained {
			return contained, err
		}
	}
	return false, nil
}

// openOrMakeJob opens the job with that name, or makes it. A program in it may
// still ask to start another outside it; without that permission, Windows would
// refuse to start it at all.
func openOrMakeJob(name string) (windows.Handle, error) {
	wide, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, fmt.Errorf("name a job: %w", err)
	}
	job, err := windows.CreateJobObject(nil, wide)
	if err != nil {
		return 0, fmt.Errorf("make a job: %w", err)
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		closeHandle(job)
		return 0, fmt.Errorf("set up a job: %w", err)
	}
	return job, nil
}

// closeHandle closes a handle this program opened. Windows refuses only a
// handle that is not open, which would be a fault in this program.
func closeHandle(handle windows.Handle) {
	if err := windows.CloseHandle(handle); err != nil {
		log.Panicf("close a handle: %v", err)
	}
}

func inJob(process, job windows.Handle) (bool, error) {
	var result int32
	if ok, _, err := procIsProcessInJob.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&result))); ok == 0 {
		return false, fmt.Errorf("IsProcessInJob: %w", err)
	}
	return result != 0, nil
}

// readMemory is GlobalMemoryStatusEx. Its "page file" is the commit limit.
func readMemory() (memoryReading, error) {
	var status struct {
		length, memoryLoad                   uint32
		physicalTotal, physicalAvailable     uint64
		commitLimit, commitAvailable         uint64
		virtualTotal, virtualAvailable, zero uint64
	}
	status.length = uint32(unsafe.Sizeof(status))
	if ok, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status))); ok == 0 {
		return memoryReading{}, fmt.Errorf("GlobalMemoryStatusEx: %w", err)
	}
	return memoryReading{
		physicalTotal: status.physicalTotal, physicalAvailable: status.physicalAvailable,
		commitLimit: status.commitLimit, commitAvailable: status.commitAvailable,
	}, nil
}

func processIDsIn(job windows.Handle) ([]uintptr, error) {
	var list struct { // JOBOBJECT_BASIC_PROCESS_ID_LIST
		assigned, listed uint32
		processIDs       [8192]uintptr
	}
	if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList,
		uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil); err != nil {
		return nil, fmt.Errorf("list the programs started from WSL: %w", err)
	}
	return list.processIDs[:list.listed], nil
}

// processIDs lists the programs in the jobs.
func (jobs wslHostJobs) processIDs() ([]uint32, error) {
	var all []uint32
	for _, job := range jobs {
		processIDs, err := processIDsIn(job)
		if err != nil {
			return nil, err
		}
		for _, processID := range processIDs {
			all = append(all, uint32(processID))
		}
	}
	return all, nil
}

func describe(processID uint32) (program, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, processID)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return program{}, errHasEnded
	}
	if err != nil {
		return program{}, err
	}
	defer closeHandle(process)
	path := make([]uint16, windows.MAX_LONG_PATH)
	length := uint32(len(path))
	if err := windows.QueryFullProcessImageName(process, 0, &path[0], &length); err != nil {
		return program{}, fmt.Errorf("QueryFullProcessImageName: %w", err)
	}
	var counters struct { // PROCESS_MEMORY_COUNTERS_EX
		size, pageFaultCount             uint32
		peakWorkingSet, workingSet       uintptr
		peakPagedPool, pagedPool         uintptr
		peakNonPagedPool, nonPagedPool   uintptr
		pagefileUsage, peakPagefileUsage uintptr
		privateUsage                     uintptr
	}
	counters.size = uint32(unsafe.Sizeof(counters))
	if ok, _, err := procGetProcessMemoryInfo.Call(uintptr(process), uintptr(unsafe.Pointer(&counters)), uintptr(counters.size)); ok == 0 {
		return program{}, fmt.Errorf("GetProcessMemoryInfo: %w", err)
	}
	return program{
		processID: processID, name: filepath.Base(windows.UTF16ToString(path[:length])),
		resident: uint64(counters.workingSet), reserved: uint64(counters.privateUsage),
	}, nil
}

// stop ends a process, after making sure that its id still belongs to a
// program in the jobs.
func (jobs wslHostJobs) stop(processID uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, processID)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil // it ended by itself
	}
	if err != nil {
		return err
	}
	defer closeHandle(process)
	started, err := jobs.contain(process)
	if err != nil {
		return err
	}
	if !started {
		return errors.New("its id now belongs to a program that was not started from WSL")
	}
	return windows.TerminateProcess(process, stoppedExitCode)
}
