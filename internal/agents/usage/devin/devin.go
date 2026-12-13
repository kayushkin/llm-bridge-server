// Package devin reads the Devin account's ACU limit from the account status
// the Devin CLI caches.
//
// Devin offers no command or ACP method that answers the limit: its terminal's
// /usage panel draws it from the CLI's GetUserStatus answer, which the CLI
// caches as <directory>/user_status.<identity digest>.bin each time it starts
// a session, `devin acp` included. The file is JSON whose payload is the
// answer's protocol buffer. Nothing documents its fields; these were matched
// against /usage on devin 3000.17.16 ("Cycle 34.70 of 1200.00 ACUs"):
//
//	13     the plan's status
//	13.1.2 the plan's name
//	13.19  ACUs used in the billing cycle (double)
//	13.20  the cycle's ACU limit (double)
//
// The cycle's reset time is not among them, so the window carries none. A
// field missing or of another wire type is an error naming it, so a Devin
// release that moves them fails loudly rather than reporting a wrong number.
package devin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
)

const (
	// WindowCycle is the window key of the billing cycle's ACUs.
	WindowCycle = "cycle"
	// SourceCLICache is the ProviderLimits.Source this package reports.
	SourceCLICache = "devin-cli-cache"
	// UnitACU is the cycle window's unit.
	UnitACU = "ACU"
)

const (
	fieldPlanStatus     = 13
	fieldPlanInfo       = 1
	fieldPlanName       = 2
	fieldCycleACUsUsed  = 19
	fieldCycleACULimit  = 20
	wireVarint          = 0
	wireFixed64         = 1
	wireLengthDelimited = 2
	wireFixed32         = 5
)

// Reader reads the newest cached account status in Directory, the Devin
// CLI's cache folder (~/.cache/devin/cli for the user it runs as).
type Reader struct {
	Directory string
}

// cachedStatus is the cache file.
type cachedStatus struct {
	Version        int    `json:"version"`
	IdentityDigest string `json:"identity_digest"`
	FetchedAtSecs  int64  `json:"fetched_at_secs"`
	Payload        string `json:"payload"`
}

// readingRecord is the raw record kept with each snapshot: what was read and
// from where, not the 200 KB payload.
type readingRecord struct {
	File          string  `json:"file"`
	FetchedAtSecs int64   `json:"fetched_at_secs"`
	PlanName      string  `json:"plan_name"`
	CycleACUsUsed float64 `json:"cycle_acus_used"`
	CycleACULimit float64 `json:"cycle_acu_limit"`
}

// Read returns the cycle's ACUs as one limit window, as of the time the CLI
// fetched them, which is the snapshot's time: a cache nobody refreshed goes
// stale on the usage page rather than looking current.
func (r Reader) Read() (*usage.ProviderLimits, []byte, error) {
	path, err := newestStatusFile(r.Directory)
	if err != nil {
		return nil, nil, err
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read devin account status: %w", err)
	}
	var cached cachedStatus
	if err := json.Unmarshal(encoded, &cached); err != nil {
		return nil, nil, fmt.Errorf("devin account status %s is not JSON: %w", path, err)
	}
	if cached.Version != 1 {
		return nil, nil, fmt.Errorf("devin account status %s is version %d; this reader knows version 1", path, cached.Version)
	}
	payload, err := base64.StdEncoding.DecodeString(cached.Payload)
	if err != nil {
		return nil, nil, fmt.Errorf("devin account status %s payload is not base64: %w", path, err)
	}
	record, err := readPlanStatus(payload)
	if err != nil {
		return nil, nil, fmt.Errorf("devin account status %s: %w", path, err)
	}
	record.File, record.FetchedAtSecs = path, cached.FetchedAtSecs
	used, limit := record.CycleACUsUsed, record.CycleACULimit
	window := &usage.LimitWindow{Used: &used, Limit: &limit, Unit: UnitACU}
	if limit > 0 {
		window.UsedPercent = used / limit * 100
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, nil, err
	}
	return &usage.ProviderLimits{
		Provider:   "devin",
		PlanType:   record.PlanName,
		Windows:    map[string]*usage.LimitWindow{WindowCycle: window},
		SnapshotAt: cached.FetchedAtSecs,
		Source:     SourceCLICache,
	}, raw, nil
}

// newestStatusFile is the most recently written user_status file: the CLI
// keeps one per identity it signed in with, and the newest is the one in use.
func newestStatusFile(directory string) (string, error) {
	paths, err := filepath.Glob(filepath.Join(directory, "user_status.*.bin"))
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", fmt.Errorf("no devin account status in %s: has the Devin CLI signed in and started a session as this user?", directory)
	}
	newest, newestInfo := "", os.FileInfo(nil)
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		if newestInfo == nil || info.ModTime().After(newestInfo.ModTime()) {
			newest, newestInfo = path, info
		}
	}
	return newest, nil
}

// readPlanStatus reads the plan's name and the cycle's ACUs from the payload.
//
// A plan with no ACU cycle carries neither ACU field. Measured on devin
// 2026.12 with a Free account: all four cached files of 2026-11-10 to
// 2026-12-11 named the plan "Free" and had no field 13.19 or 13.20. That is
// its own error, naming the plan, so the log says the account has no ACU
// limit rather than that the cache lost a field.
func readPlanStatus(payload []byte) (readingRecord, error) {
	status, err := lengthDelimitedField(payload, fieldPlanStatus)
	if err != nil {
		return readingRecord{}, fmt.Errorf("plan status (field %d): %w", fieldPlanStatus, err)
	}
	var record readingRecord
	used, usedErr := doubleField(status, fieldCycleACUsUsed)
	limit, limitErr := doubleField(status, fieldCycleACULimit)
	if errors.Is(usedErr, errFieldMissing) && errors.Is(limitErr, errFieldMissing) {
		name, err := planName(status)
		if err != nil {
			return readingRecord{}, err
		}
		return readingRecord{}, fmt.Errorf("the %q plan reports no ACU cycle: fields %d.%d and %d.%d are both absent, so there is no ACU limit to read",
			name, fieldPlanStatus, fieldCycleACUsUsed, fieldPlanStatus, fieldCycleACULimit)
	}
	if usedErr != nil {
		return readingRecord{}, fmt.Errorf("cycle ACUs used (field %d.%d): %w", fieldPlanStatus, fieldCycleACUsUsed, usedErr)
	}
	if limitErr != nil {
		return readingRecord{}, fmt.Errorf("cycle ACU limit (field %d.%d): %w", fieldPlanStatus, fieldCycleACULimit, limitErr)
	}
	record.CycleACUsUsed, record.CycleACULimit = used, limit
	if record.PlanName, err = planName(status); err != nil {
		return readingRecord{}, err
	}
	return record, nil
}

// planName is the plan's name from the plan status message.
func planName(status []byte) (string, error) {
	info, err := lengthDelimitedField(status, fieldPlanInfo)
	if err != nil {
		return "", fmt.Errorf("plan info (field %d.%d): %w", fieldPlanStatus, fieldPlanInfo, err)
	}
	name, err := lengthDelimitedField(info, fieldPlanName)
	if err != nil {
		return "", fmt.Errorf("plan name (field %d.%d.%d): %w", fieldPlanStatus, fieldPlanInfo, fieldPlanName, err)
	}
	return string(name), nil
}

var errFieldMissing = errors.New("missing")

func lengthDelimitedField(message []byte, number uint64) ([]byte, error) {
	value, err := findField(message, number, wireLengthDelimited)
	return value, err
}

func doubleField(message []byte, number uint64) (float64, error) {
	value, err := findField(message, number, wireFixed64)
	if err != nil {
		return 0, err
	}
	var bits uint64
	for index := 7; index >= 0; index-- {
		bits = bits<<8 | uint64(value[index])
	}
	return math.Float64frombits(bits), nil
}

// findField returns the bytes of the first field with this number, refusing
// one of another wire type.
func findField(message []byte, number uint64, wireType uint64) ([]byte, error) {
	for position := 0; position < len(message); {
		key, read := varint(message[position:])
		if read == 0 {
			return nil, errors.New("truncated field key")
		}
		position += read
		size, err := fieldSize(message[position:], key&7)
		if err != nil {
			return nil, err
		}
		start := position
		if key&7 == wireLengthDelimited {
			length, lengthRead := varint(message[position:])
			if lengthRead == 0 {
				return nil, errors.New("truncated field length")
			}
			start = position + lengthRead
			// Compared before the conversion to int, which a length near
			// 2^64 would turn negative and slip past the bounds check.
			if length > uint64(len(message)-start) {
				return nil, errors.New("truncated field")
			}
			size = lengthRead + int(length)
		}
		if position+size > len(message) {
			return nil, errors.New("truncated field")
		}
		if key>>3 == number {
			if key&7 != wireType {
				return nil, fmt.Errorf("wire type %d, want %d", key&7, wireType)
			}
			return message[start : position+size], nil
		}
		position += size
	}
	return nil, errFieldMissing
}

// fieldSize is how many bytes follow a field's key, for every wire type but
// length-delimited, whose size findField reads itself.
func fieldSize(rest []byte, wireType uint64) (int, error) {
	switch wireType {
	case wireVarint:
		_, read := varint(rest)
		if read == 0 {
			return 0, errors.New("truncated varint")
		}
		return read, nil
	case wireFixed64:
		return 8, nil
	case wireFixed32:
		return 4, nil
	case wireLengthDelimited:
		return 0, nil
	default:
		return 0, fmt.Errorf("unknown wire type %d", wireType)
	}
}

// varint decodes one protocol buffer varint and how many bytes it took; 0
// bytes means it was truncated.
func varint(data []byte) (uint64, int) {
	var value uint64
	for index := 0; index < len(data) && index < 10; index++ {
		value |= uint64(data[index]&0x7f) << (7 * index)
		if data[index] < 0x80 {
			return value, index + 1
		}
	}
	return 0, 0
}
