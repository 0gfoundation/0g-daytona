// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/daytonaio/runner/pkg/cache"
	"github.com/daytonaio/runner/pkg/common"
	"github.com/docker/docker/client"
)

const testSandboxId = "0d0a1b2c-3d4e-5f60-7a89-bcdef0123456"

const testBackupRef = "registry:6000/daytona/backup-" + testSandboxId + ":20260101-120000"

func newTestDockerClient(t *testing.T, api client.APIClient) (*DockerClient, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d := &DockerClient{
		apiClient:       api,
		backupInfoCache: cache.NewBackupInfoCache(context.Background(), time.Hour),
		pullTracker:     &common.Tracker[string]{},
		logger:          logger,
	}
	d.backupImageRemoveTimeout = 2 * time.Second
	d.backupTimeoutMin = 60
	return d, &buf
}

func waitForResult(t *testing.T, check func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
