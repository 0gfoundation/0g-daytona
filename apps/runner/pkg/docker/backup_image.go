// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"strings"
	"sync"
	"time"
)

type lockTimeoutError struct{ sandboxId string }

func (e lockTimeoutError) Error() string {
	return "timed out waiting for the backup image lock of sandbox " + e.sandboxId
}

func errLockTimeout(sandboxId string) error {
	return lockTimeoutError{sandboxId}
}

const backupRepoPrefix = "backup-"

func backupImageSandboxId(imageRef string) (string, bool) {
	repository := imageRef
	if idx := strings.LastIndex(imageRef, ":"); idx > strings.LastIndex(imageRef, "/") {
		repository = imageRef[:idx]
	}
	slash := strings.LastIndex(repository, "/")
	if slash == -1 {
		return "", false
	}
	name := repository[slash+1:]
	if !strings.HasPrefix(name, backupRepoPrefix) {
		return "", false
	}
	sandboxId := strings.TrimPrefix(name, backupRepoPrefix)
	if !isUuid(sandboxId) {
		return "", false
	}
	return sandboxId, true
}

func isUuid(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return false
			}
		}
	}
	return true
}

func (d *DockerClient) backupImageLock(sandboxId string) *sync.Mutex {
	d.backupImageLocksMutex.Lock()
	defer d.backupImageLocksMutex.Unlock()
	if d.backupImageLocks == nil {
		d.backupImageLocks = map[string]*sync.Mutex{}
	}
	mu, ok := d.backupImageLocks[sandboxId]
	if !ok {
		mu = &sync.Mutex{}
		d.backupImageLocks[sandboxId] = mu
	}
	return mu
}

func (d *DockerClient) acquireBackupImageLock(sandboxId string, wait time.Duration) func() {
	mu := d.backupImageLock(sandboxId)
	locked := mu.TryLock()
	if !locked && wait > 0 {
		deadline := time.NewTimer(wait)
		defer deadline.Stop()
		locked = func() bool {
			for !mu.TryLock() {
				select {
				case <-deadline.C:
					return false
				case <-time.After(50 * time.Millisecond):
				}
			}
			return true
		}()
	}
	if !locked {
		return nil
	}
	return mu.Unlock
}

func (d *DockerClient) holdBackupImageLockForTest(sandboxId string) func() {
	return d.acquireBackupImageLock(sandboxId, 5*time.Second)
}

func (d *DockerClient) removeBackupImage(ctx context.Context, sandboxId, imageRef string) error {
	release := d.acquireBackupImageLock(sandboxId, d.backupImageRemoveTimeout)
	if release == nil {
		return errLockTimeout(sandboxId)
	}
	defer release()
	if _, err := d.ContainerInspect(ctx, sandboxId); err == nil {
		return nil
	}
	return d.RemoveImage(ctx, imageRef, false)
}
