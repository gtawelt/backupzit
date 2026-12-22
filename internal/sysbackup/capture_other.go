//go:build !linux

package sysbackup

import (
	"context"
	"errors"

	"github.com/max-zit/backupzit/internal/repo"
)

// ErrUnsupported is returned on systems other than Linux.
var ErrUnsupported = errors.New("system backup and restore are available on Linux; use disk images on Windows")

// Capture is Linux only.
func Capture(context.Context, *repo.Repository) (*repo.SystemLayout, []string, error) {
	return nil, nil, ErrUnsupported
}

// Restore is Linux only.
func Restore(context.Context, *repo.Repository, *repo.Snapshot, RestoreOptions) (*RestoreResult, error) {
	return nil, ErrUnsupported
}

// ListDisks is Linux only.
func ListDisks(context.Context) ([]BlockDisk, error) { return nil, ErrUnsupported }
