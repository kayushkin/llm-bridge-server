package devin

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func protoKey(number, wireType uint64) []byte { return binary.AppendUvarint(nil, number<<3|wireType) }

func protoBytes(number uint64, value []byte) []byte {
	out := append(protoKey(number, wireLengthDelimited), binary.AppendUvarint(nil, uint64(len(value)))...)
	return append(out, value...)
}

func protoDouble(number uint64, value float64) []byte {
	return binary.LittleEndian.AppendUint64(protoKey(number, wireFixed64), math.Float64bits(value))
}

func protoVarint(number, value uint64) []byte {
	return binary.AppendUvarint(protoKey(number, wireVarint), value)
}

// statusPayload builds a payload shaped like Devin's: other fields around the
// plan status, and other fields inside it.
func statusPayload(used, limit float64) []byte {
	info := append(protoVarint(1, 12), protoBytes(fieldPlanName, []byte("Test Plan"))...)
	status := protoBytes(fieldPlanInfo, info)
	status = append(status, protoVarint(8, math.MaxUint64)...)
	status = append(status, protoDouble(fieldCycleACUsUsed, used)...)
	status = append(status, protoDouble(fieldCycleACULimit, limit)...)
	status = append(status, protoDouble(23, limit)...)
	payload := append(protoVarint(1, 1), protoBytes(3, []byte("someone"))...)
	return append(payload, protoBytes(fieldPlanStatus, status)...)
}

func writeStatus(t *testing.T, directory, digest string, fetchedAt int64, payload []byte, modified time.Time) {
	t.Helper()
	encoded, _ := json.Marshal(cachedStatus{Version: 1, IdentityDigest: digest, FetchedAtSecs: fetchedAt, Payload: base64.StdEncoding.EncodeToString(payload)})
	path := filepath.Join(directory, "user_status."+digest+".bin")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
}

func TestReadTakesTheNewestStatusFilesCycleACUs(t *testing.T) {
	directory := t.TempDir()
	now := time.Now()
	writeStatus(t, directory, "aaaa", 100, statusPayload(1, 1200), now.Add(-time.Hour))
	writeStatus(t, directory, "bbbb", 200, statusPayload(300, 1200), now)

	limits, raw, err := Reader{Directory: directory}.Read()
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	window := limits.Windows[WindowCycle]
	if limits.Provider != "devin" || limits.SnapshotAt != 200 || limits.PlanType != "Test Plan" || limits.Source != SourceCLICache {
		t.Errorf("limits = %+v; want the newest file's reading", limits)
	}
	if *window.Used != 300 || *window.Limit != 1200 || window.UsedPercent != 25 || window.Unit != UnitACU || window.ResetsAt != nil {
		t.Errorf("cycle = %+v; want 300 of 1200 ACU, 25%%, no reset time", window)
	}
	if !strings.Contains(string(raw), `"cycle_acus_used":300`) || len(raw) > 500 {
		t.Errorf("raw record = %s; want the reading, not the payload", raw)
	}
}

func TestReadFailsLoudlyOnAPayloadWithoutTheFields(t *testing.T) {
	directory := t.TempDir()
	writeStatus(t, directory, "cccc", 100, protoBytes(fieldPlanStatus, protoDouble(fieldCycleACUsUsed, 3)), time.Now())
	if _, _, err := (Reader{Directory: directory}).Read(); err == nil || !strings.Contains(err.Error(), "cycle ACU limit (field 13.20): missing") {
		t.Fatalf("err = %v; want the missing limit named", err)
	}
	writeStatus(t, directory, "cccc", 100, protoBytes(fieldPlanStatus, protoVarint(fieldCycleACUsUsed, 3)), time.Now())
	if _, _, err := (Reader{Directory: directory}).Read(); err == nil || !strings.Contains(err.Error(), "wire type 0, want 1") {
		t.Fatalf("err = %v; want the wrong wire type named", err)
	}
	if _, _, err := (Reader{Directory: t.TempDir()}).Read(); err == nil || !strings.Contains(err.Error(), "no devin account status") {
		t.Fatalf("err = %v; want an empty folder named", err)
	}
}

// A plan with no ACU cycle (Devin's Free plan) carries neither ACU field; the
// error names the plan instead of a lost field.
func TestAPlanWithNoACUCycleIsNamed(t *testing.T) {
	directory := t.TempDir()
	info := protoBytes(fieldPlanName, []byte("Free"))
	status := append(protoBytes(fieldPlanInfo, info), protoVarint(8, 2500)...)
	writeStatus(t, directory, "dddd", 100, protoBytes(fieldPlanStatus, status), time.Now())
	_, _, err := (Reader{Directory: directory}).Read()
	if err == nil || !strings.Contains(err.Error(), `the "Free" plan reports no ACU cycle`) {
		t.Fatalf("err = %v; want the plan with no ACU cycle named", err)
	}
}

// A corrupt cache file is an error, never a panic: the limits refresher reads
// it in the server's own process.
func TestReadRefusesALengthThatRunsPastThePayload(t *testing.T) {
	directory := t.TempDir()
	for name, payload := range map[string][]byte{
		"a length larger than any int": binary.AppendUvarint(protoKey(fieldPlanStatus, wireLengthDelimited), math.MaxUint64),
		"a length past the end":        binary.AppendUvarint(protoKey(fieldPlanStatus, wireLengthDelimited), 50),
		"a length cut short":           append(protoKey(fieldPlanStatus, wireLengthDelimited), 0x80),
	} {
		writeStatus(t, directory, "dddd", 100, payload, time.Now())
		if _, _, err := (Reader{Directory: directory}).Read(); err == nil || !strings.Contains(err.Error(), "truncated") {
			t.Errorf("%s: err = %v; want the truncation named", name, err)
		}
	}
}
