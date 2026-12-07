package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type bundleEntry struct {
	header   tar.Header
	contents string
}

func sessionToolsBundle(t *testing.T, entries ...bundleEntry) []byte {
	t.Helper()
	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(compressed)
	for _, entry := range entries {
		header := entry.header
		header.Size = int64(len(entry.contents))
		if header.Mode == 0 {
			header.Mode = 0755
		}
		if err := archive.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write([]byte(entry.contents)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func command(name, contents string) bundleEntry {
	return bundleEntry{header: tar.Header{Name: name, Typeflag: tar.TypeReg}, contents: contents}
}

func TestTheRunnerKeepsTheSessionCommandsTheBridgeServes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := &fakeBinaryServer{}
	server.content.Store(sessionToolsBundle(t, command("bridge-button", "#!/bin/sh\necho first\n"), command("bridge-agent", "binary")))
	server.modified.Store(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	bridge := httptest.NewServer(server)
	t.Cleanup(bridge.Close)

	directory, err := installCurrentSessionTools(bridge.URL)
	if err != nil {
		t.Fatal(err)
	}
	button := filepath.Join(directory, "bridge-button")
	if got, _ := os.ReadFile(button); string(got) != "#!/bin/sh\necho first\n" {
		t.Fatalf("bridge-button holds %q", got)
	}
	if info, err := os.Stat(button); err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("bridge-button: %v, mode %v", err, info.Mode())
	}

	// Nothing newer: the bridge answers 304 and the folder stays.
	if _, err := installCurrentSessionTools(bridge.URL); err != nil {
		t.Fatal(err)
	}
	if got := server.fullAnswers.Load(); got != 1 {
		t.Fatalf("the bridge sent the bundle %d times, want 1", got)
	}

	// A newer bundle replaces the folder whole: a command it drops is gone.
	server.content.Store(sessionToolsBundle(t, command("bridge-button", "#!/bin/sh\necho second\n")))
	server.modified.Store(time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC))
	if _, err := installCurrentSessionTools(bridge.URL); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(button); string(got) != "#!/bin/sh\necho second\n" {
		t.Fatalf("after the newer bundle bridge-button holds %q", got)
	}
	if _, err := os.Stat(filepath.Join(directory, "bridge-agent")); !os.IsNotExist(err) {
		t.Fatalf("bridge-agent is still there after a bundle without it: %v", err)
	}
}

func TestABundleHoldingAnythingButPlainTopLevelFilesIsRefused(t *testing.T) {
	cases := map[string]bundleEntry{
		"a path out of the folder": command("../bridge-button", "x"),
		"a path into a subfolder":  command("bin/bridge-button", "x"),
		"a link":                   {header: tar.Header{Name: "bridge-button", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
		"a folder":                 {header: tar.Header{Name: "tools", Typeflag: tar.TypeDir}},
	}
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			server := &fakeBinaryServer{}
			server.content.Store(sessionToolsBundle(t, command("bridge-agent", "binary"), entry))
			server.modified.Store(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
			bridge := httptest.NewServer(server)
			t.Cleanup(bridge.Close)

			if _, err := installCurrentSessionTools(bridge.URL); err == nil {
				t.Fatal("the bundle was taken")
			}
			directory, err := sessionToolsDirectory()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(directory); !os.IsNotExist(err) {
				t.Fatalf("the session commands folder exists after a refused bundle: %v", err)
			}
			// The refused download is not kept, so the next check asks again.
			if _, err := os.Stat(directory + ".tar.gz"); !os.IsNotExist(err) {
				t.Fatalf("the refused bundle was kept: %v", err)
			}
		})
	}
}

func TestTheSessionCommandsComeFirstOnAChildsPath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	environment := []string{"PATH=/usr/bin", "HOME=/home/x", "PATH=/usr/local/bin:/usr/bin"}

	if _, ok, err := pathWithSessionTools(environment); err != nil || ok {
		t.Fatalf("with no folder: ok=%v err=%v, want nothing added", ok, err)
	}

	directory, err := sessionToolsDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(directory, 0755); err != nil {
		t.Fatal(err)
	}
	path, ok, err := pathWithSessionTools(environment)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if want := "PATH=" + directory + ":/usr/local/bin:/usr/bin"; path != want {
		t.Fatalf("PATH entry %q, want %q", path, want)
	}
	if got, _, _ := pathWithSessionTools([]string{"HOME=/home/x"}); !strings.HasPrefix(got, "PATH="+directory) {
		t.Fatalf("with no PATH at all: %q", got)
	}
}
