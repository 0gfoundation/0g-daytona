// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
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
}
