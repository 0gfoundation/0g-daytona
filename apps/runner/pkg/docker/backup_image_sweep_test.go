// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func sweepBackupRef(reg *testRegistry, sandboxId, tag string) string {
	return reg.host() + "/daytona/backup-" + sandboxId + ":" + tag
}

const newestTag = "20260102-090000"

const olderTag = "20260101-090000"

func newSweepClient(t *testing.T, api *fakeApiClient) (*DockerClient, *bytes.Buffer) {
	d, buf := newTestDockerClient(t, api)
	d.backupImageRegistryTimeout = 300 * time.Millisecond
	return d, buf
}

func TestSweepRemovesImageWhenNewestBackupComplete(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{tags: []string{olderTag, newestTag}})
	api := newFakeApiClient(t)
	ref := sweepBackupRef(reg, testSandboxId, newestTag)
	api.addImage(ref, 2048, ref)
	d, _ := newSweepClient(t, api)

	d.sweepBackupImages(context.Background())

	if api.imagePresent(ref) {
		t.Errorf("backup image with a complete newest registry copy must be removed")
	}
}

func TestSweepRemovesImageWhenRegistryHasDeletedAllTags(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{deleted: true})
	api := newFakeApiClient(t)
	ref := sweepBackupRef(reg, testSandboxId, newestTag)
	api.addImage(ref, 2048, ref)
	d, _ := newSweepClient(t, api)

	d.sweepBackupImages(context.Background())

	if api.imagePresent(ref) {
		t.Errorf("backup image of a deleted sandbox must be removed")
	}
}

func TestSweepKeepsImageWhenRepositoryUnknown(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{unknown: true})
	api := newFakeApiClient(t)
	ref := sweepBackupRef(reg, testSandboxId, newestTag)
	api.addImage(ref, 2048, ref)
	d, buf := newSweepClient(t, api)

	d.sweepBackupImages(context.Background())

	if !api.imagePresent(ref) {
		t.Errorf("image with no registry copy must be kept")
	}
	if !strings.Contains(buf.String(), "Backup image sweep finished") {
		t.Errorf("sweep must end with one log line, got: %s", buf.String())
	}
}

func TestSweepKeepsImageWhenNewestBackupIncomplete(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{
		tags:        []string{newestTag},
		missingBlob: "sha256:" + strings.Repeat("b", 64),
	})
	api := newFakeApiClient(t)
	ref := sweepBackupRef(reg, testSandboxId, newestTag)
	api.addImage(ref, 2048, ref)
	d, _ := newSweepClient(t, api)

	d.sweepBackupImages(context.Background())

	if !api.imagePresent(ref) {
		t.Errorf("image whose newest registry backup is incomplete must be kept")
	}
}

func TestSweepKeepsImageWhenRegistryUnclear(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{serverError: true})
	api := newFakeApiClient(t)
	ref := sweepBackupRef(reg, testSandboxId, newestTag)
	api.addImage(ref, 2048, ref)
	d, _ := newSweepClient(t, api)

	d.sweepBackupImages(context.Background())

	if !api.imagePresent(ref) {
		t.Errorf("image with no clear registry answer must be kept")
	}
}

func TestSweepRemovesOnlyBackupTag(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{deleted: true})
	api := newFakeApiClient(t)
	backupRef := sweepBackupRef(reg, testSandboxId, newestTag)
	otherTag := reg.host() + "/daytona/daytona-snap:latest"
	api.addImage(backupRef, 2048, backupRef, otherTag)
	d, _ := newSweepClient(t, api)

	d.sweepBackupImages(context.Background())

	if !api.imagePresent(backupRef) {
		t.Fatalf("image must stay present while its other tag remains")
	}
	calls, forces := api.imageRemoveCalls(backupRef)
	if calls != 1 {
		t.Fatalf("backup tag removed %d times, want 1", calls)
	}
	for _, f := range forces {
		if f {
			t.Errorf("backup tag removed with force=true, want force=false")
		}
	}
}

func TestSweepKeepsImageWhenContainerAppears(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{deleted: true, onTagsList: func() {}})
	api := newFakeApiClient(t)
	ref := sweepBackupRef(reg, testSandboxId, newestTag)
	api.addImage(ref, 2048, ref)
	d, _ := newSweepClient(t, api)

	reg.mu.Lock()
	repo := reg.repos["daytona/backup-"+testSandboxId]
	repo.onTagsList = func() {
		api.addContainer(testSandboxId, runningContainer(ref))
	}
	reg.mu.Unlock()

	d.sweepBackupImages(context.Background())

	if !api.imagePresent(ref) {
		t.Errorf("image must stay when a container starts using it during the sweep")
	}
}

func TestSweepNotHeldUpByHangingRegistry(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{hang: true})
	otherSandbox := "99999999-8888-7777-6666-555555555555"
	reg.setRepo("daytona/backup-"+otherSandbox, &testRegistryRepo{unknown: true})
	api := newFakeApiClient(t)
	hangingRef := sweepBackupRef(reg, testSandboxId, newestTag)
	otherRef := sweepBackupRef(reg, otherSandbox, newestTag)
	api.addImage(hangingRef, 2048, hangingRef)
	api.addImage(otherRef, 4096, otherRef)
	d, _ := newSweepClient(t, api)

	done := make(chan struct{})
	go func() {
		d.sweepBackupImages(context.Background())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sweep was held up by a hanging registry")
	}
	if !api.imagePresent(otherRef) {
		t.Errorf("the second image must have been judged after the hanging one")
	}
}

func TestSweepSkipsBusyLockedImage(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{deleted: true})
	api := newFakeApiClient(t)
	ref := sweepBackupRef(reg, testSandboxId, newestTag)
	api.addImage(ref, 2048, ref)
	d, _ := newSweepClient(t, api)

	release := d.acquireBackupImageLockCtx(context.Background(), testSandboxId)
	d.sweepBackupImages(context.Background())
	release()

	if !api.imagePresent(ref) {
		t.Errorf("image must be skipped, not removed, while its sandbox lock is held")
	}
}
