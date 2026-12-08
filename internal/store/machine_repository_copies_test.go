package store

import (
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestMachineRepositoryCopiesKeepTheLatestReportPerMachine(t *testing.T) {
	s := testStore(t)
	readAt := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	report := func(branch string, at time.Time) msg.RepositoryCopiesReport {
		return msg.RepositoryCopiesReport{RepositoriesFolder: "/tmp/repos", ReadAt: at,
			Copies: []msg.RepositoryCopy{{Path: "/tmp/repos/project", Branch: branch}}}
	}
	if err := s.RecordMachineRepositoryCopies("m_laptop", report("main", readAt)); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMachineRepositoryCopies("m_laptop", report("side", readAt.Add(10*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMachineRepositoryCopies("m_server", report("main", readAt)); err != nil {
		t.Fatal(err)
	}

	latest, err := s.LatestMachineRepositoryCopies()
	if err != nil {
		t.Fatal(err)
	}
	if len(latest) != 2 || latest["m_laptop"].Copies[0].Branch != "side" || !latest["m_laptop"].ReadAt.Equal(readAt.Add(10*time.Minute)) {
		t.Fatalf("latest %+v", latest)
	}

	if err := s.RecordMachineRepositoryCopies("", report("main", readAt)); err == nil {
		t.Fatal("a report with no machine id must be refused")
	}
	if err := s.RecordMachineRepositoryCopies("m_laptop", msg.RepositoryCopiesReport{}); err == nil {
		t.Fatal("a report with no read time must be refused")
	}
}
