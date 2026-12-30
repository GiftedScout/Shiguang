package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
	"unicode/utf8"
)

const (
	emptyJournal = `{"version":1,"years":{},"todos":[],"ideas":[]}`
	maxSize      = 32 << 20
)

var yearKey = regexp.MustCompile(`^[0-9]{4}$`)

// Check the storage envelope here; the UI validates individual entries.
func validJournal(data []byte) bool {
	var doc map[string]json.RawMessage
	if !utf8.Valid(data) || json.Unmarshal(data, &doc) != nil || string(doc["version"]) != "1" ||
		!startsWith(doc["todos"], '[') || !startsWith(doc["ideas"], '[') {
		return false
	}
	var years map[string]json.RawMessage
	if json.Unmarshal(doc["years"], &years) != nil || years == nil {
		return false
	}
	for key, raw := range years {
		var y map[string]json.RawMessage
		if !yearKey.MatchString(key) || json.Unmarshal(raw, &y) != nil || !startsWith(y["days"], '{') ||
			!startsWith(y["notes"], '[') || !startsWith(y["reviews"], '{') {
			return false
		}
	}
	return true
}

func startsWith(raw json.RawMessage, ch byte) bool {
	return len(raw) > 0 && raw[0] == ch
}

func ensureDir(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", path)
	}
	return nil
}

// Hold the lock for the process lifetime, including when using another port.
func openStore(dir string) (*os.File, error) {
	if err := ensureDir(dir); err != nil {
		return nil, err
	}
	lock, err := lockFile(filepath.Join(dir, ".lock"))
	if err != nil {
		return nil, fmt.Errorf("cannot lock data directory (already running?): %w", err)
	}
	if err := initialize(dir); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func initialize(dir string) error {
	path := filepath.Join(dir, "journal.json")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return err // Never recreate an existing, even unreadable, journal.
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 1 || entries[0].Name() != ".lock" {
		return errors.New("journal.json missing in non-empty data directory; check your backups")
	}
	return atomicWrite(path, []byte(emptyJournal))
}

func loadJournal(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil, errors.New("invalid journal file or size")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSize || !validJournal(data) {
		return nil, errors.New("invalid journal format")
	}
	return data, nil
}

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".shiguang-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func backup(dir string, data []byte, restore bool, now time.Time) error {
	folder := filepath.Join(dir, "backups")
	if err := ensureDir(folder); err != nil {
		return err
	}
	name := now.Format("2006-01-02_15")
	if restore {
		name = "before-import-" + now.Format("2006-01-02_150405.000000000")
	}
	path := filepath.Join(folder, name+".json")
	info, err := os.Lstat(path)
	if err == nil {
		if restore || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("backup path occupied: %s", path)
		}
		return nil // First save this hour already captured the previous journal.
	}
	if !os.IsNotExist(err) {
		return err
	}
	return atomicWrite(path, data)
}
