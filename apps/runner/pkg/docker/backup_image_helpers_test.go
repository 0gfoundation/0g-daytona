// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/daytonaio/runner/pkg/cache"
	"github.com/daytonaio/runner/pkg/common"
	"github.com/docker/docker/client"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

const testSandboxId = "0d0a1b2c-3d4e-5f60-7a89-bcdef0123456"

const testBackupRef = "registry:6000/daytona/backup-" + testSandboxId + ":20260101-120000"

func newTestDockerClient(t *testing.T, api client.APIClient) (*DockerClient, *syncBuffer) {
	t.Helper()
	buf := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d := &DockerClient{
		apiClient:       api,
		backupInfoCache: cache.NewBackupInfoCache(context.Background(), time.Hour),
		pullTracker:     &common.Tracker[string]{},
		logger:          logger,
	}
	d.backupImageRemoveTimeout = 2 * time.Second
	d.backupTimeoutMin = 60
	return d, buf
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
