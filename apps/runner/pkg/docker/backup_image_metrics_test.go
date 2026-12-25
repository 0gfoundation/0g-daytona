// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func holdSandboxLock(t *testing.T, d *DockerClient, sandboxId string) {
	t.Helper()
	release := d.acquireBackupImageLockCtx(context.Background(), sandboxId)
	t.Cleanup(release)
}

func TestBackupImageGaugesAbsence(t *testing.T) {
	backupImages.Reset()
	backupImagesBytes.Reset()

	if got := testutil.CollectAndCount(backupImages); got != 0 {
		t.Errorf("backup image gauge must be absent before the first sweep, got %d series", got)
	}
	if got := testutil.CollectAndCount(backupImagesBytes); got != 0 {
		t.Errorf("backup image bytes gauge must be absent before the first sweep, got %d series", got)
	}

	reg := newTestRegistry(t)
	reg.setRepo("daytona/backup-"+testSandboxId, &testRegistryRepo{deleted: true})
	api := newFakeApiClient(t)
	nothingRef := sweepBackupRef(reg, testSandboxId, newestTag)
	api.addImage(nothingRef, 8, nothingRef)
	d, _ := newSweepClient(t, api)

	api.mu.Lock()
	delete(api.images, nothingRef)
	api.mu.Unlock()

	d.sweepBackupImages(context.Background())

	if got := testutil.CollectAndCount(backupImages); got != 0 {
		t.Errorf("a sweep with no backup images must not create series, got %d", got)
	}
	if got := testutil.CollectAndCount(backupImagesBytes); got != 0 {
		t.Errorf("a sweep with no backup images must not create bytes series, got %d", got)
	}
}

func TestBackupImageGaugesFourStatesAfterOneSweep(t *testing.T) {
	reg := newTestRegistry(t)
	api := newFakeApiClient(t)
	const inUseSandbox = "aaaaaaaa-0000-0000-0000-000000000001"
	const busySandbox = "aaaaaaaa-0000-0000-0000-000000000002"
	const noCopySandbox = "aaaaaaaa-0000-0000-0000-000000000003"
	const unclearSandbox = "aaaaaaaa-0000-0000-0000-000000000004"

	reg.setRepo("daytona/backup-"+inUseSandbox, &testRegistryRepo{deleted: true})
	reg.setRepo("daytona/backup-"+busySandbox, &testRegistryRepo{deleted: true})
	reg.setRepo("daytona/backup-"+noCopySandbox, &testRegistryRepo{unknown: true})
	reg.setRepo("daytona/backup-"+unclearSandbox, &testRegistryRepo{serverError: true})

	inUseRef := sweepBackupRef(reg, inUseSandbox, newestTag)
	busyRef := sweepBackupRef(reg, busySandbox, newestTag)
	noCopyRef := sweepBackupRef(reg, noCopySandbox, newestTag)
	unclearRef := sweepBackupRef(reg, unclearSandbox, newestTag)

	api.addImage(inUseRef, 1000, inUseRef)
	api.addImage(busyRef, 2000, busyRef)
	api.addImage(noCopyRef, 3000, noCopyRef)
	api.addImage(unclearRef, 4000, unclearRef)

	api.addContainer(inUseSandbox, runningContainer(inUseRef))

	d, _ := newSweepClient(t, api)
	backupImages.Reset()
	backupImagesBytes.Reset()
	holdSandboxLock(t, d, busySandbox)

	d.sweepBackupImages(context.Background())

	expected := `
# HELP daytona_runner_backup_images Local backup images by state
# TYPE daytona_runner_backup_images gauge
daytona_runner_backup_images{state="in_use"} 1
daytona_runner_backup_images{state="leftover"} 1
daytona_runner_backup_images{state="no_copy"} 1
daytona_runner_backup_images{state="unclear"} 1
`
	if err := testutil.GatherAndCompare(prometheus.DefaultGatherer, strings.NewReader(expected), "daytona_runner_backup_images"); err != nil {
		t.Errorf("backup image gauges wrong: %v", err)
	}

	expectedBytes := `
# HELP daytona_runner_backup_images_bytes Local backup images by state, in bytes
# TYPE daytona_runner_backup_images_bytes gauge
daytona_runner_backup_images_bytes{state="in_use"} 1000
daytona_runner_backup_images_bytes{state="leftover"} 2000
daytona_runner_backup_images_bytes{state="no_copy"} 3000
daytona_runner_backup_images_bytes{state="unclear"} 4000
`
	if err := testutil.GatherAndCompare(prometheus.DefaultGatherer, strings.NewReader(expectedBytes), "daytona_runner_backup_images_bytes"); err != nil {
		t.Errorf("backup image bytes gauges wrong: %v", err)
	}
}

func TestBackupImageGaugesUpdatedAfterDestroyRemoval(t *testing.T) {
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer(testBackupRef))
	api.addImage(testBackupRef, 4096, testBackupRef)
	const inUseSandbox = "aaaaaaaa-0000-0000-0000-000000000001"
	inUseRef := "registry:6000/daytona/backup-" + inUseSandbox + ":20260101-120000"
	api.addImage(inUseRef, 1024, inUseRef)
	api.addContainer(inUseSandbox, runningContainer(inUseRef))
	d, _ := newSweepClient(t, api)
	backupImages.Reset()
	backupImagesBytes.Reset()
	d.backupImageVerdictsStore(testSandboxId, "unclear")

	if err := d.Destroy(context.Background(), testSandboxId); err != nil {
		t.Fatalf("Destroy failed: %v", err)
	}
	waitForResult(t, func() bool { return !api.imagePresent(testBackupRef) }, "destroy removal")

	expected := `
# HELP daytona_runner_backup_images Local backup images by state
# TYPE daytona_runner_backup_images gauge
daytona_runner_backup_images{state="in_use"} 1
`
	if err := testutil.GatherAndCompare(prometheus.DefaultGatherer, strings.NewReader(expected), "daytona_runner_backup_images"); err != nil {
		t.Errorf("gauges must be refreshed after the destroy removal: %v", err)
	}
	d.backupImageLocksMutex.Lock()
	_, stillThere := d.backupImageRegistryVerdicts[testSandboxId]
	d.backupImageLocksMutex.Unlock()
	if stillThere {
		t.Errorf("the verdict of a sandbox whose image is gone must not stay in the map")
	}
}

func TestSweepPrunesVerdictsOfGoneImages(t *testing.T) {
	api := newFakeApiClient(t)
	d, _ := newSweepClient(t, api)
	d.backupImageVerdictsStore("12345678-1234-1234-1234-123456789012", "no_copy")

	d.sweepBackupImages(context.Background())

	d.backupImageLocksMutex.Lock()
	_, stillThere := d.backupImageRegistryVerdicts["12345678-1234-1234-1234-123456789012"]
	d.backupImageLocksMutex.Unlock()
	if stillThere {
		t.Error("the verdict of a sandbox whose image is gone must be pruned")
	}
}
