//go:build !linux

// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"
	"os"
)

func checkSameFile(*os.File, string) error               { return errConflict }
func lockFile(context.Context, string) (*os.File, error) { return nil, errConflict }
