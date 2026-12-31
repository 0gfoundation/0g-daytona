// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/daytonaio/common-go/pkg/timer"
	"github.com/daytonaio/runner/internal/sandboxusage"
	"github.com/daytonaio/runner/pkg/api/dto"
	"github.com/daytonaio/runner/pkg/common"
	"github.com/daytonaio/runner/pkg/models/enums"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/strslice"
)

// failedStartStopTimeout is how long the runner may take to stop a container whose start failed.
const failedStartStopTimeout = time.Minute

func (d *DockerClient) Start(ctx context.Context, containerId string, authToken *string, metadata map[string]string) (_ *container.InspectResponse, _ string, failure error) {
	defer timer.Timer()()

	defer func() {
		if failure != nil {
			d.stopAfterFailedStart(ctx, containerId, failure)
		}
	}()

	// Cancel a backup if it's already in progress
	backup_context, ok := backup_context_map.Get(containerId)
	if ok {
		backup_context.cancel()
	}

	c, err := d.ContainerInspect(ctx, containerId)
	if err != nil {
		return nil, "", err
	}

	if c.State.Running {
		containerIP := GetContainerIpAddress(ctx, c)
		if containerIP == "" {
			return nil, "", errors.New("sandbox IP not found? Is the sandbox started?")
		}

		if isAndroidDeviceContainer(c) {
			if err := d.waitForAdbRunning(ctx, containerIP); err != nil {
				return nil, "", err
			}
			return c, "", nil
		}

		daemonVersion, err := d.waitForDaemonRunning(ctx, containerIP, authToken)
		if err != nil {
			return nil, "", err
		}

		return c, daemonVersion, nil
	}

	// Re-establish FUSE mounts that may have died since the container was last running.
	if volumesJSON, ok := metadata["volumes"]; ok {
		var volumes []dto.VolumeDTO
		if err := json.Unmarshal([]byte(volumesJSON), &volumes); err == nil && len(volumes) > 0 {
			_, err = d.getVolumesMountPathBinds(ctx, volumes)
			if err != nil {
				d.logger.ErrorContext(ctx, "Failed to ensure volume FUSE mounts", "error", err)
			}
		}
	}

	// 0G: the sandbox's environment file still holds its last run's figures;
	// the collector writes a current one once the container runs.
	if err := sandboxusage.ClearEnvFile(d.sandboxEnvDir, containerId); err != nil {
		d.logger.WarnContext(ctx, "Failed to clear the sandbox's environment file", "containerId", containerId, "error", err)
	}

	err = d.apiClient.ContainerStart(ctx, containerId, container.StartOptions{})
	if err != nil {
		return nil, "", err
	}

	// make sure container is running
	runningContainer, err := d.waitForContainerRunning(ctx, containerId)
	if err != nil {
		return nil, "", err
	}

	containerIP := GetContainerIpAddress(ctx, runningContainer)
	if containerIP == "" {
		return nil, "", errors.New("sandbox IP not found? Is the sandbox started?")
	}

	// Android-device sandboxes do not run the daytona daemon. Readiness is signaled by
	// the ADB port accepting TCP connections inside the container.
	if isAndroidDeviceContainer(runningContainer) {
		if err := d.waitForAdbRunning(ctx, containerIP); err != nil {
			return nil, "", err
		}

		if metadata["limitNetworkEgress"] == "true" {
			go func() {
				containerShortId := c.ID[:12]
				if err := d.netRulesManager.SetNetworkLimiter(containerShortId, containerIP); err != nil {
					d.logger.ErrorContext(ctx, "Failed to set network limiter", "error", err)
				}
			}()
		}

		return runningContainer, "", nil
	}

	if !d.useSnapshotEntrypoint && !slices.Equal(c.Config.Entrypoint, strslice.StrSlice{common.DAEMON_PATH}) {
		processesCtx := context.Background()
		go func() {
			if err := d.startDaytonaDaemon(processesCtx, containerId, c.Config.WorkingDir); err != nil {
				d.logger.ErrorContext(ctx, "Failed to start Daytona daemon", "error", err)
			}
		}()
	}

	// If daemon is the sandbox entrypoint (common.DAEMON_PATH), it is started as part of the sandbox;
	// Otherwise, the daemon is started separately above.
	// In either case, we wait for it here.
	daemonVersion, err := d.waitForDaemonRunning(ctx, containerIP, authToken)
	if err != nil {
		return nil, "", err
	}

	if metadata["limitNetworkEgress"] == "true" {
		go func() {
			containerShortId := c.ID[:12]
			err = d.netRulesManager.SetNetworkLimiter(containerShortId, containerIP)
			if err != nil {
				d.logger.ErrorContext(ctx, "Failed to set network limiter", "error", err)
			}
		}()
	}

	return runningContainer, daemonVersion, nil
}

// stopAfterFailedStart stops a container whose start is about to be reported as failed. The API then
// lists the sandbox as errored, so nobody else would stop it. A start that ended because ctx did is
// not reported: the job is carried out again.
func (d *DockerClient) stopAfterFailedStart(ctx context.Context, containerId string, cause error) {
	if ctx.Err() != nil {
		return
	}
	if state, err := d.GetSandboxState(ctx, containerId); err == nil && state != enums.SandboxStateStarted && state != enums.SandboxStateStarting {
		return
	}
	d.logger.WarnContext(ctx, "Start failed, stopping the container", "containerId", containerId, "error", cause)

	stopCtx, cancel := context.WithTimeout(ctx, failedStartStopTimeout)
	defer cancel()
	if err := d.Stop(stopCtx, containerId, false); err != nil {
		d.logger.ErrorContext(ctx, "Failed to stop a container whose start failed", "containerId", containerId, "error", err)
	}
}

func (d *DockerClient) waitForContainerRunning(ctx context.Context, containerId string) (*container.InspectResponse, error) {
	defer timer.Timer()()

	timeout := time.Duration(d.sandboxStartTimeoutSec) * time.Second
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-timeoutCtx.Done():
			return nil, errors.New("timeout waiting for the sandbox to start - please ensure that your entrypoint is long-running")
		case <-ticker.C:
			c, err := d.ContainerInspect(timeoutCtx, containerId)
			if err != nil {
				return nil, err
			}

			if c.State.Running {
				return c, nil
			}
		}
	}
}
