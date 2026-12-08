// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

func checkSameFile(f *os.File, path string) error {
	s, err := f.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(s, current) {
		return errConflict
	}
	return nil
}

func lockFile(ctx context.Context, path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			err = checkSameFile(f, path)
			if err == nil {
				return f, nil
			}
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || !sleep(wait, 100*time.Millisecond) {
			break
		}
	}
	f.Close()
	return nil, err
}
