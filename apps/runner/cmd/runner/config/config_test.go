// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package config

import (
	"testing"
	"time"
)

func loadBackupSweepConfig(t *testing.T) (*Config, error) {
	t.Helper()
	oldConfig := config
	config = nil
	t.Cleanup(func() { config = oldConfig })
	return GetConfig()
}

func requireRunnerEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DAYTONA_API_URL", "http://api.example")
	t.Setenv("DAYTONA_RUNNER_TOKEN", "token")
	t.Setenv("RUNNER_DOMAIN", "127.0.0.1")
}

func TestBackupImageSweepIntervalDefault(t *testing.T) {
	requireRunnerEnv(t)
	cfg, err := loadBackupSweepConfig(t)
	if err != nil {
		t.Fatalf("GetConfig failed: %v", err)
	}
	if cfg.BackupImageSweepInterval != 24*time.Hour {
		t.Errorf("BACKUP_IMAGE_SWEEP_INTERVAL default = %v, want 24h", cfg.BackupImageSweepInterval)
	}
}

func TestBackupImageSweepIntervalZeroDisablesSweep(t *testing.T) {
	requireRunnerEnv(t)
	t.Setenv("BACKUP_IMAGE_SWEEP_INTERVAL", "0")
	cfg, err := loadBackupSweepConfig(t)
	if err != nil {
		t.Fatalf("GetConfig must accept 0 to switch the sweep off: %v", err)
	}
	if cfg.BackupImageSweepInterval != 0 {
		t.Errorf("BACKUP_IMAGE_SWEEP_INTERVAL = %v, want 0", cfg.BackupImageSweepInterval)
	}
}

func TestBackupImageSweepIntervalTooShort(t *testing.T) {
	requireRunnerEnv(t)
	t.Setenv("BACKUP_IMAGE_SWEEP_INTERVAL", "5m")
	_, err := loadBackupSweepConfig(t)
	if err == nil {
		t.Error("BACKUP_IMAGE_SWEEP_INTERVAL below 10m must be rejected")
	}
}
