// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type diskStore string

type journalRecord struct {
	Schema int
	Digest string
	Data   json.RawMessage
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func atomicWrite(path string, contents []byte) error {
	return atomicReplace(path, contents, nil)
}

func atomicReplace(path string, contents []byte, check func() error) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(contents); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if check != nil {
		if err = check(); err != nil {
			return err
		}
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}

func privateDir(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return fmt.Errorf("unsafe_directory")
	}
	return nil
}

func (d diskStore) Save(section string, value series) error {
	if !identifier.MatchString(section) || !validSeries(value) {
		return fmt.Errorf("invalid_journal")
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data, err := json.Marshal(journalRecord{1, revision(payload), payload})
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(string(d), section+".json"), data)
}

func (d diskStore) load(e *engine) error {
	entries, err := os.ReadDir(string(d))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		section := strings.TrimSuffix(entry.Name(), ".json")
		if section == entry.Name() || !identifier.MatchString(section) {
			continue
		}
		var record journalRecord
		var value series
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 64*1024 {
			e.blocked[section] = true
			continue
		}
		raw, err := os.ReadFile(filepath.Join(string(d), entry.Name()))
		if err != nil || json.Unmarshal(raw, &record) != nil || record.Schema != 1 ||
			revision(record.Data) != record.Digest || json.Unmarshal(record.Data, &value) != nil || !validSeries(value) {
			e.blocked[section] = true
			continue
		}
		e.series[section] = value
	}
	return nil
}

func validSeries(s series) bool {
	if s.Attempts < 0 || s.Attempts > limit || s.ResolvedAttempts < 0 || s.ResolvedAttempts > limit ||
		s.RetrySeconds < 0 || s.RetrySeconds > 99999999 || s.Attempts > 0 && s.Began.IsZero() ||
		s.Began.IsZero() && s.Resolved.IsZero() {
		return false
	}
	if s.Pending != nil {
		op := s.Pending
		return s.Attempts > 0 && identifier.MatchString(op.ID) && op.Version != "" &&
			len(op.Before) > 0 && (op.After == nil || len(op.After) == len(op.Before))
	}
	return true
}
