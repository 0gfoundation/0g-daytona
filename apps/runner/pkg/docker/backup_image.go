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
	return d.acquireBackupImageLockCtx(context.Background(), sandboxId)
}

func (d *DockerClient) acquireBackupImageLockCtx(ctx context.Context, sandboxId string) func() {
	mu := d.backupImageLock(sandboxId)
	if mu.TryLock() {
		return mu.Unlock
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if mu.TryLock() {
				return mu.Unlock
			}
		}
	}
}

func (d *DockerClient) holdBackupImageLockForTest(sandboxId string) func() {
	return d.acquireBackupImageLock(sandboxId, 0)
}

func (d *DockerClient) removeBackupImage(ctx context.Context, sandboxId, imageRef string) error {
	release := d.acquireBackupImageLockCtx(ctx, sandboxId)
	if release == nil {
		return errLockTimeout(sandboxId)
	}
	defer release()
	return d.removeBackupImageLocked(ctx, sandboxId, imageRef)
}

func (d *DockerClient) removeBackupImageLocked(ctx context.Context, sandboxId, imageRef string) error {
	if ct, err := d.ContainerInspect(ctx, sandboxId); err == nil {
		if ct.Config != nil && ct.Config.Image == imageRef {
			d.logger.InfoContext(ctx, "Backup image is used by a container again, keeping it", "sandboxId", sandboxId, "image", imageRef)
			return nil
		}
	}
	return d.RemoveImage(ctx, imageRef, false)
}

func (d *DockerClient) removeBackupImageAfterContainerGone(sandboxId, imageRef string) {
	backupSandbox, ok := backupImageSandboxId(imageRef)
	if !ok || backupSandbox != sandboxId {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), d.backupImageRemoveTimeout)
	defer cancel()
	if err := d.removeBackupImage(ctx, sandboxId, imageRef); err != nil {
		d.logger.WarnContext(ctx, "Failed to remove the backup image of a destroyed sandbox", "sandboxId", sandboxId, "image", imageRef, "error", err)
	}
}
