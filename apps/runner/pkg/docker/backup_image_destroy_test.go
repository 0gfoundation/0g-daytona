// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/daytonaio/runner/pkg/api/dto"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/errdefs"
)

func backupTestBackupDto() dto.CreateBackupDTO {
	registry := "registry:6000"
	project := "daytona"
	return dto.CreateBackupDTO{
		Registry: dto.RegistryDTO{Url: registry, Project: &project},
		Snapshot: testBackupRef,
	}
}

func stoppedContainer(imageRef string) container.InspectResponse {
	ct := runningContainer(imageRef)
	ct.State.Status = container.StateExited
	ct.State.ExitCode = 0
	return ct
}

func runningContainer(imageRef string) container.InspectResponse {
	return container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{
			ID: testSandboxId,
			State: &container.State{
				Status: container.StateRunning,
			},
		},
		Config: &container.Config{Image: imageRef},
	}
}

func TestCreateBackupPushRefusedForGoodLeavesNoImage(t *testing.T) {
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer("registry:6000/daytona/daytona-snap:latest"))
	d, _ := newTestDockerClient(t, api)
	api.setPushScript(testBackupRef, []error{errdefs.Forbidden(errors.New("denied: requested access to the resource is denied"))})

	err := d.CreateBackup(context.Background(), testSandboxId, backupTestBackupDto())
	if err == nil {
		t.Fatal("expected push error to be returned")
	}

	if api.imagePresent(testBackupRef) {
		t.Errorf("backup image %s still present after a push refused for good", testBackupRef)
	}
}

func TestCreateBackupPushCancelledLeavesNoImage(t *testing.T) {
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer("registry:6000/daytona/daytona-snap:latest"))
	d, _ := newTestDockerClient(t, api)
	api.setPushScript(testBackupRef, []error{context.Canceled})

	err := d.CreateBackup(context.Background(), testSandboxId, backupTestBackupDto())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	if api.imagePresent(testBackupRef) {
		t.Errorf("backup image %s still present after a cancelled push", testBackupRef)
	}
}

func TestDestroyRemovesRestoredBackupImage(t *testing.T) {
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer(testBackupRef))
	api.addImage(testBackupRef, 4096, testBackupRef)
	d, _ := newTestDockerClient(t, api)

	if err := d.Destroy(context.Background(), testSandboxId); err != nil {
		t.Fatalf("Destroy failed: %v", err)
	}

	waitForResult(t, func() bool { return !api.imagePresent(testBackupRef) }, "backup image removal")
	calls, forces := api.imageRemoveCalls(testBackupRef)
	if calls != 1 {
		t.Errorf("image removed %d times, want 1", calls)
	}
	for _, f := range forces {
		if f {
			t.Errorf("image removed with force=true, want force=false")
		}
	}
}

func TestDestroyKeepsSnapshotImage(t *testing.T) {
	snapshotRef := "registry:6000/daytona/daytona-abcdef:latest"
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer(snapshotRef))
	api.addImage(snapshotRef, 4096, snapshotRef)
	d, _ := newTestDockerClient(t, api)

	if err := d.Destroy(context.Background(), testSandboxId); err != nil {
		t.Fatalf("Destroy failed: %v", err)
	}

	waitForResult(t, func() bool { return true }, "nothing")
	calls, _ := api.imageRemoveCalls(snapshotRef)
	if calls != 0 {
		t.Errorf("snapshot image removed %d times, want 0", calls)
	}
	if !api.imagePresent(snapshotRef) {
		t.Errorf("snapshot image %s must stay", snapshotRef)
	}
}

func TestDestroyKeepsBackupImageOfOtherSandbox(t *testing.T) {
	otherSandbox := "11111111-2222-3333-4444-555555555555"
	otherRef := "registry:6000/daytona/backup-" + otherSandbox + ":20260101-120000"
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer(otherRef))
	api.addImage(otherRef, 4096, otherRef)
	d, _ := newTestDockerClient(t, api)

	if err := d.Destroy(context.Background(), testSandboxId); err != nil {
		t.Fatalf("Destroy failed: %v", err)
	}
	d.removeBackupImageAfterContainerGone(testSandboxId, otherRef)

	calls, _ := api.imageRemoveCalls(otherRef)
	if calls != 0 {
		t.Errorf("image of another sandbox removed %d times, want 0", calls)
	}
	if !api.imagePresent(otherRef) {
		t.Errorf("image of another sandbox %s must stay", otherRef)
	}
}

func TestDestroyKeepsImageWhileRestoreUnderWay(t *testing.T) {
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer(testBackupRef))
	api.addImage(testBackupRef, 4096, testBackupRef)
	d, _ := newTestDockerClient(t, api)

	release := d.acquireBackupImageLockCtx(context.Background(), testSandboxId)

	if err := d.Destroy(context.Background(), testSandboxId); err != nil {
		t.Fatalf("Destroy failed: %v", err)
	}

	api.addContainer(testSandboxId, stoppedContainer(testBackupRef))
	release()
	time.Sleep(200 * time.Millisecond)

	calls, _ := api.imageRemoveCalls(testBackupRef)
	if calls != 0 {
		t.Errorf("image in use by a restore removed %d times, want 0", calls)
	}
	if !api.imagePresent(testBackupRef) {
		t.Errorf("image %s in use by a restore must stay", testBackupRef)
	}
}

func TestDestroySucceedsWhenRemovalFails(t *testing.T) {
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer(testBackupRef))
	api.addImage(testBackupRef, 4096, testBackupRef)
	api.setRemoveError(testBackupRef, errors.New("driver refuse to delete"))
	d, buf := newTestDockerClient(t, api)

	if err := d.Destroy(context.Background(), testSandboxId); err != nil {
		t.Fatalf("Destroy must not fail when image removal fails: %v", err)
	}

	waitForResult(t, func() bool {
		return strings.Contains(buf.String(), "driver refuse to delete")
	}, "removal failure in the log")
}

func TestDestroyReturnsWhileRemovalStillRuns(t *testing.T) {
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer(testBackupRef))
	api.addImage(testBackupRef, 4096, testBackupRef)
	d, _ := newTestDockerClient(t, api)
	finish := api.holdImageRemoval(testBackupRef)

	done := make(chan error, 1)
	go func() {
		done <- d.Destroy(context.Background(), testSandboxId)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Destroy failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Destroy did not return while the image removal was still running")
	}

	finish()
	waitForResult(t, func() bool { return !api.imagePresent(testBackupRef) }, "image removal after unblock")
}

func TestDestroyJudgesBackupImageOfAlreadyDestroyedSandbox(t *testing.T) {
	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{deleted: true})
	ref := sweepBackupRef(reg, testSandboxId, newestTag)
	api := newFakeApiClient(t)
	ct := stoppedContainer(ref)
	ct.State.Status = container.StateDead
	api.addContainer(testSandboxId, ct)
	api.addImage(ref, 4096, ref)
	d, buf := newTestDockerClient(t, api)
	d.backupImageRegistryTimeout = 300 * time.Millisecond

	if err := d.Destroy(context.Background(), testSandboxId); err != nil {
		t.Fatalf("Destroy failed: %v", err)
	}

	waitForResult(t, func() bool {
		return strings.Contains(buf.String(), "used by a container again")
	}, "the already-destroyed path to judge the backup image")

	api.mu.Lock()
	delete(api.containers, testSandboxId)
	api.mu.Unlock()
	d.sweepBackupImages(context.Background())

	if api.imagePresent(ref) {
		t.Errorf("once no container holds it, the image must go at the next sweep")
	}
}

func TestBackupImageSandboxId(t *testing.T) {
	if id, ok := backupImageSandboxId(testBackupRef); !ok || id != testSandboxId {
		t.Errorf("backupImageSandboxId(%q) = (%q, %v), want (%q, true)", testBackupRef, id, ok, testSandboxId)
	}
	notBackup := []string{
		"registry:6000/daytona/daytona-snap:latest",
		"registry:6000/daytona/backup-not-a-uuid:latest",
		"daytona-snap",
		"",
	}
	for _, ref := range notBackup {
		if _, ok := backupImageSandboxId(ref); ok {
			t.Errorf("backupImageSandboxId(%q) must not be a backup image", ref)
		}
	}
}
