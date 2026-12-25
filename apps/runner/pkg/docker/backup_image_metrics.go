// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const (
	backupImageStateInUse    = "in_use"
	backupImageStateLeftover = "leftover"
	backupImageStateNoCopy   = "no_copy"
	backupImageStateUnclear  = "unclear"
)

var backupImages = promauto.NewGaugeVec(
	prometheus.GaugeOpts{
		Name: "daytona_runner_backup_images",
		Help: "Local backup images by state",
	},
	[]string{"state"},
)

var backupImagesBytes = promauto.NewGaugeVec(
	prometheus.GaugeOpts{
		Name: "daytona_runner_backup_images_bytes",
		Help: "Local backup images by state, in bytes",
	},
	[]string{"state"},
)

func (d *DockerClient) refreshBackupImageGauges(ctx context.Context) {
	images, err := d.apiClient.ImageList(ctx, image.ListOptions{})
	if err != nil {
		d.logger.WarnContext(ctx, "Reading the image list for the backup image gauges failed", "error", err)
		return
	}
	containers, err := d.apiClient.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		d.logger.WarnContext(ctx, "Reading the container list for the backup image gauges failed", "error", err)
		return
	}

	used := map[string]bool{}
	for _, c := range containers {
		if c.ImageID != "" {
			used[c.ImageID] = true
		}
		if c.Image != "" {
			used[c.Image] = true
		}
	}

	counts := map[string]int{}
	sizes := map[string]int64{}
	present := map[string]bool{}
	seen := map[string]bool{}
	for _, img := range images {
		ref, sandboxId, ok := backupTagOf(img)
		if !ok {
			continue
		}
		if seen[img.ID] {
			continue
		}
		seen[img.ID] = true
		present[sandboxId] = true
		state := backupImageStateLeftover
		if used[img.ID] || used[ref] {
			state = backupImageStateInUse
		} else if verdict := d.backupImageVerdictOf(sandboxId); verdict != "" {
			state = verdict
		}
		counts[state]++
		sizes[state] += img.Size
	}

	d.backupImageVerdictsPrune(present)

	for _, state := range []string{backupImageStateInUse, backupImageStateLeftover, backupImageStateNoCopy, backupImageStateUnclear} {
		if counts[state] > 0 {
			backupImages.WithLabelValues(state).Set(float64(counts[state]))
			backupImagesBytes.WithLabelValues(state).Set(float64(sizes[state]))
		} else {
			backupImages.DeleteLabelValues(state)
			backupImagesBytes.DeleteLabelValues(state)
		}
	}
}

func (d *DockerClient) backupImageVerdictOf(sandboxId string) string {
	d.backupImageLocksMutex.Lock()
	defer d.backupImageLocksMutex.Unlock()
	return d.backupImageRegistryVerdicts[sandboxId]
}

func (d *DockerClient) backupImageVerdictsPrune(present map[string]bool) {
	d.backupImageLocksMutex.Lock()
	defer d.backupImageLocksMutex.Unlock()
	for sandboxId := range d.backupImageRegistryVerdicts {
		if !present[sandboxId] {
			delete(d.backupImageRegistryVerdicts, sandboxId)
		}
	}
}
