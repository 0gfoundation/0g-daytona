// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"

	"github.com/daytonaio/common-go/pkg/log"
	"github.com/daytonaio/common-go/pkg/timer"
	"github.com/daytonaio/runner/pkg/api/dto"

	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/registry"
	"github.com/docker/docker/pkg/jsonmessage"
)

func (d *DockerClient) PullImage(ctx context.Context, imageName string, reg *dto.RegistryDTO, sandboxId *string) (*image.InspectResponse, error) {
	defer timer.Timer()()

	tag := "latest"
	lastColonIndex := strings.LastIndex(imageName, ":")
	if lastColonIndex != -1 {
		tag = imageName[lastColonIndex+1:]
	}

	if tag != "latest" {
		inspect, err := d.apiClient.ImageInspect(ctx, imageName)
		if err == nil {
			return &inspect, nil
		}
	}

	d.logger.InfoContext(ctx, "Pulling image", "imageName", imageName)

	if sandboxId != nil {
		d.pullTracker.Add(*sandboxId)
		defer d.pullTracker.Remove(*sandboxId)
	}

	err := retryUntilBudget(
		ctx,
		d.pullRetryInterval,
		d.pullRetryBudget,
		isRegistryUnreachable,
		func(pullErr error) {
			d.logger.WarnContext(ctx, "The registry is not reachable for the pull, waiting to retry", "imageName", imageName, "interval", d.pullRetryInterval, "budget", d.pullRetryBudget, "error", pullErr)
		},
		func(attempts int, gaveUp bool) {
			if gaveUp {
				d.logger.ErrorContext(ctx, "Pulling image gave up while the registry was not reachable", "imageName", imageName, "attempts", attempts)
				return
			}
			d.logger.InfoContext(ctx, "Image pulled after waiting for the registry", "imageName", imageName, "attempts", attempts)
		},
		func() error {
			responseBody, err := d.apiClient.ImagePull(ctx, imageName, image.PullOptions{
				RegistryAuth: getRegistryAuth(reg),
				Platform:     "linux/amd64",
			})
			if err != nil {
				return err
			}
			defer responseBody.Close()

			return jsonmessage.DisplayJSONMessagesStream(responseBody, io.Writer(&log.DebugLogWriter{}), 0, true, nil)
		},
	)
	if err != nil {
		return nil, err
	}

	d.logger.InfoContext(ctx, "Image pulled successfully", "imageName", imageName)

	inspect, err := d.apiClient.ImageInspect(ctx, imageName)
	if err != nil {
		return nil, err
	}

	return &inspect, nil
}

func getRegistryAuth(reg *dto.RegistryDTO) string {
	if reg == nil || !reg.HasAuth() {
		// Sometimes registry auth fails if "" is sent, so sending "empty" instead
		return "empty"
	}

	authConfig := registry.AuthConfig{
		Username: *reg.Username,
		Password: *reg.Password,
	}
	encodedJSON, err := json.Marshal(authConfig)
	if err != nil {
		// Sometimes registry auth fails if "" is sent, so sending "empty" instead
		return "empty"
	}

	return base64.URLEncoding.EncodeToString(encodedJSON)
}
