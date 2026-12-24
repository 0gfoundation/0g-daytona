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
	log := buf.String()
	if !strings.Contains(log, "Backup image sweep finished") {
		t.Errorf("sweep must end with one log line, got: %s", log)
	}
	if !strings.Contains(log, "keptNoCopy=1") {
		t.Errorf("log must count one image kept for want of a copy: %s", log)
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
	d, buf := newSweepClient(t, api)

	d.sweepBackupImages(context.Background())

	if !api.imagePresent(ref) {
		t.Errorf("image with no clear registry answer must be kept")
	}
	if !strings.Contains(buf.String(), "keptUnclear=1") {
		t.Errorf("log must count one image kept because the registry did not answer: %s", buf.String())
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
	d, buf := newSweepClient(t, api)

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
	if !strings.Contains(buf.String(), "skippedInUse=1") {
		t.Errorf("log must count the image taken up again: %s", buf.String())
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
	case <-time.After(1 * time.Second):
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

func TestSweepKeepsImageNewerThanRegistryNewest(t *testing.T) {
	reg := newTestRegistry(t)
	const localNewer = "20260103-090000"
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{tags: []string{olderTag}})
	api := newFakeApiClient(t)
	ref := sweepBackupRef(reg, testSandboxId, localNewer)
	api.addImage(ref, 2048, ref)
	d, _ := newSweepClient(t, api)

	d.sweepBackupImages(context.Background())

	if !api.imagePresent(ref) {
		t.Fatalf("an image newer than every registry tag may be the only copy, it must be kept")
	}

	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{tags: []string{olderTag, "20260104-090000"}})
	d.sweepBackupImages(context.Background())

	if api.imagePresent(ref) {
		t.Errorf("with a newer complete registry tag the image must go")
	}
}

func TestSweepCountsOnlyActuallyRemovedImages(t *testing.T) {
	reg := newTestRegistry(t)
	const otherSandbox = "99999999-8888-7777-6666-555555555555"
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{deleted: true})
	reg.setRepo("daytona/backup-"+otherSandbox, &testRegistryRepo{deleted: true})
	api := newFakeApiClient(t)
	removedRef := sweepBackupRef(reg, testSandboxId, newestTag)
	reusedRef := sweepBackupRef(reg, otherSandbox, newestTag)
	api.addImage(removedRef, 2048, removedRef)
	api.addImage(reusedRef, 8192, reusedRef)
	d, buf := newSweepClient(t, api)

	reg.mu.Lock()
	reg.repos["daytona/backup-"+otherSandbox].onTagsList = func() {
		api.addContainer(otherSandbox, runningContainer(reusedRef))
	}
	reg.mu.Unlock()

	d.sweepBackupImages(context.Background())

	log := buf.String()
	if api.imagePresent(removedRef) {
		t.Fatalf("the removable image must be removed")
	}
	if !api.imagePresent(reusedRef) {
		t.Fatalf("the image taken up again must be kept")
	}
	if !strings.Contains(log, "removed=1") {
		t.Errorf("log must count one removed image: %s", log)
	}
	if !strings.Contains(log, "removedBytes=2048") {
		t.Errorf("log must count only the removed image's bytes: %s", log)
	}
}

func TestStartBackupImageSweepSweepsOnSchedule(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{deleted: true})
	api := newFakeApiClient(t)
	ref := sweepBackupRef(reg, testSandboxId, newestTag)
	api.addImage(ref, 2048, ref)
	d, buf := newSweepClient(t, api)
	d.backupImageSweepInterval = 50 * time.Millisecond
	d.backupImageSweepFirstDelay = 20 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.StartBackupImageSweep(ctx)

	waitForResult(t, func() bool { return !api.imagePresent(ref) }, "first scheduled sweep")
	waitForResult(t, func() bool {
		return strings.Count(buf.String(), "Backup image sweep finished") >= 2
	}, "second scheduled sweep")
}

func TestStartBackupImageSweepDisabled(t *testing.T) {
	api := newFakeApiClient(t)
	ref := testBackupRef
	api.addImage(ref, 2048, ref)
	d, buf := newSweepClient(t, api)
	d.backupImageSweepInterval = 0
	d.backupImageSweepFirstDelay = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.StartBackupImageSweep(ctx)

	time.Sleep(100 * time.Millisecond)
	if buf.String() != "" {
		t.Errorf("a disabled sweep must do nothing, log: %s", buf.String())
	}
	if !api.imagePresent(ref) {
		t.Errorf("a disabled sweep must not remove images")
	}
}
