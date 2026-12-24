// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/daytonaio/runner/pkg/models/enums"
)

func TestSecondCreateBackupReplacesAHangingOne(t *testing.T) {
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer("registry:6000/daytona/daytona-snap:latest"))
	d, _ := newTestDockerClient(t, api)
	pushStarted, releasePush := api.hangPushUntil(testBackupRef, 1)

	firstDone := make(chan error, 1)
	go func() {
		firstDone <- d.CreateBackup(context.Background(), testSandboxId, backupTestBackupDto())
	}()

	select {
	case <-pushStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first backup never started pushing")
	}

	secondDone := make(chan error, 1)
	go func() {
		secondDone <- d.CreateBackup(context.Background(), testSandboxId, backupTestBackupDto())
	}()

	time.Sleep(100 * time.Millisecond)
	releasePush()

	select {
	case err := <-firstDone:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("first backup should end cancelled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first backup never ended")
	}

	select {
	case err := <-secondDone:
		if err != nil {
			t.Errorf("second backup should be pushed, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second backup never ended")
	}

	info, err := d.backupInfoCache.Get(context.Background(), testSandboxId)
	if err != nil {
		t.Fatalf("backup info cache read failed: %v", err)
	}
	if info.State != enums.BackupStateCompleted {
		t.Errorf("backup state = %s, want %s", info.State, enums.BackupStateCompleted)
	}
	if api.imagePresent(testBackupRef) {
		t.Errorf("committed backup image %s must be removed", testBackupRef)
	}
	if _, ok := backup_context_map.Get(testSandboxId); ok {
		t.Error("backup context map must not keep the first backup's entry")
	}
}

func TestCreateBackupWithoutLockCommitsNothing(t *testing.T) {
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer("registry:6000/daytona/daytona-snap:latest"))
	d, secondBuf := newTestDockerClient(t, api)
	d.backupTimeoutMin = 0

	release := d.acquireBackupImageLockCtx(context.Background(), testSandboxId)
	defer release()

	err := d.CreateBackup(context.Background(), testSandboxId, backupTestBackupDto())
	if err == nil {
		t.Fatal("expected an error when the lock is held and the backup times out")
	}
	if !strings.Contains(secondBuf.String(), "waiting for the backup image lock") {
		t.Errorf("the backup must report it gave up on the lock: %s", secondBuf.String())
	}

	if api.imagePresent(testBackupRef) {
		t.Errorf("nothing must be committed while another one holds the lock")
	}
	info, infoErr := d.backupInfoCache.Get(context.Background(), testSandboxId)
	if infoErr != nil {
		t.Fatalf("backup info cache read failed: %v", infoErr)
	}
	if info.State == enums.BackupStateCompleted {
		t.Errorf("backup state = %s, want a failed or cancelled commit", info.State)
	}
}
