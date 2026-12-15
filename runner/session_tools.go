package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The commands an agent runs to reach its own session — bridge-button,
// bridge-subscribe, bridge-share-file, bridge-image, bridge-ask-administrator,
// bridge-agent, bridge-sessions, bridge-peer and bridge-mcp — reach a runner
// machine as one
// bundle per system: a gzipped tar the bridge serves as `session-tools`
// (scripts/build-runner-session-tools.sh makes it, from the list in
// scripts/runner-session-tools.txt). The runner
// keeps the bundle current as it keeps its wrappers current, unpacks it into
// its own folder, and puts that folder first on every harness child's PATH.
// The commands post to the URLs in the session's environment, which name
// this runner's own address for the bridge.

// sessionToolsMaximumFileBytes refuses a bundle entry larger than any of the
// commands it carries could be.
const sessionToolsMaximumFileBytes = 256 << 20

// sessionToolsDirectory is where the runner unpacks the session commands.
func sessionToolsDirectory() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "llm-bridge", "session-tools"), nil
}

// installCurrentSessionTools makes the session commands the ones the bridge
// serves now and answers the folder that holds them.
func installCurrentSessionTools(serverURL string) (string, error) {
	directory, err := sessionToolsDirectory()
	if err != nil {
		return "", err
	}
	archive := directory + ".tar.gz"
	endpoint, err := buildBinaryURL(serverURL, "session-tools")
	if err != nil {
		return "", err
	}
	replaced, err := installCurrentBinary(endpoint, archive)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(directory); !replaced && statErr == nil {
		return directory, nil
	}
	if err := unpackSessionTools(archive, directory); err != nil {
		// Without the archive the next check downloads it again; with it,
		// the bridge would answer 304 and the folder would stay as it is.
		if removeErr := os.Remove(archive); removeErr != nil {
			return "", errors.Join(err, fmt.Errorf("remove %s so the next check downloads it again: %w", archive, removeErr))
		}
		return "", err
	}
	return directory, nil
}

// unpackSessionTools replaces directory with the commands in archive. It
// unpacks into a new folder beside it and swaps the two, so a session never
// finds the folder half written.
func unpackSessionTools(archive, directory string) error {
	unpacked, err := os.MkdirTemp(filepath.Dir(directory), filepath.Base(directory)+".new-*")
	if err != nil {
		return err
	}
	if err := unpackSessionToolsInto(archive, unpacked); err != nil {
		return errors.Join(err, os.RemoveAll(unpacked))
	}
	if err := os.Chmod(unpacked, 0755); err != nil {
		return errors.Join(err, os.RemoveAll(unpacked))
	}
	previous := directory + ".previous"
	if err := os.RemoveAll(previous); err != nil {
		return errors.Join(err, os.RemoveAll(unpacked))
	}
	if err := os.Rename(directory, previous); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Join(err, os.RemoveAll(unpacked))
	}
	if err := os.Rename(unpacked, directory); err != nil {
		return errors.Join(fmt.Errorf("install %s: %w", directory, err), os.RemoveAll(unpacked))
	}
	return os.RemoveAll(previous)
}

// unpackSessionToolsInto writes every command in archive into directory. The
// bundle holds plain files at its top level and nothing else; anything else
// refuses the whole bundle.
func unpackSessionToolsInto(archive, directory string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("read %s: %w", archive, err)
	}
	defer compressed.Close()
	entries := tar.NewReader(compressed)
	unpacked := 0
	for {
		header, err := entries.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", archive, err)
		}
		if err := checkSessionToolEntry(header); err != nil {
			return fmt.Errorf("%s: %w", archive, err)
		}
		if err := writeSessionTool(filepath.Join(directory, header.Name), entries); err != nil {
			return err
		}
		unpacked++
	}
	if unpacked == 0 {
		return fmt.Errorf("%s holds no commands", archive)
	}
	return nil
}

func checkSessionToolEntry(header *tar.Header) error {
	if header.Typeflag != tar.TypeReg {
		return fmt.Errorf("entry %q is not a plain file", header.Name)
	}
	if header.Name == "" || header.Name == "." || header.Name == ".." || strings.ContainsAny(header.Name, `/\`) {
		return fmt.Errorf("entry %q is not a plain file name", header.Name)
	}
	if header.Size > sessionToolsMaximumFileBytes {
		return fmt.Errorf("entry %q is %d bytes, over %d", header.Name, header.Size, sessionToolsMaximumFileBytes)
	}
	return nil
}

func writeSessionTool(path string, contents io.Reader) error {
	tool, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(tool, io.LimitReader(contents, sessionToolsMaximumFileBytes)); err != nil {
		return errors.Join(fmt.Errorf("write %s: %w", path, err), tool.Close())
	}
	return tool.Close()
}

// pathWithSessionTools is the PATH entry a harness child gets: the session
// commands' folder first, then the PATH in environment (the last one, as exec
// reads it). It answers false when the runner has no such folder yet.
func pathWithSessionTools(environment []string) (string, bool, error) {
	directory, err := sessionToolsDirectory()
	if err != nil {
		return "", false, err
	}
	if _, err := os.Stat(directory); errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	path := ""
	for _, entry := range environment {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			path = value
		}
	}
	if path == "" {
		return "PATH=" + directory, true, nil
	}
	return "PATH=" + directory + string(os.PathListSeparator) + path, true, nil
}
