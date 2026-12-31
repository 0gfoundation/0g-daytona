// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/daytonaio/runner/pkg/api/dto"
	"github.com/daytonaio/runner/pkg/common"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// oneContainerDocker is a Docker with at most one container. Nothing answers on the daemon's port in it.
type oneContainerDocker struct {
	client.APIClient
	gone       bool
	running    bool
	unreadable int // looks at the container that fail
	startErr   error
	onStart    func()
	stops      int
}

func (f *oneContainerDocker) ContainerInspect(context.Context, string) (container.InspectResponse, error) {
	if f.gone {
		return container.InspectResponse{}, errdefs.NotFound(errors.New("No such container: sb-1"))
	}
	if f.unreadable > 0 {
		f.unreadable--
		return container.InspectResponse{}, errors.New("Cannot connect to the Docker daemon")
	}
	status := container.StateExited
	if f.startErr != nil {
		status = container.StateCreated
	}
	if f.running {
		status = container.StateRunning
	}
	return container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{
			ID:         "sb-1-0123456789abcdef",
			State:      &container.State{Status: status, Running: f.running},
			HostConfig: &container.HostConfig{},
		},
		Config: &container.Config{Entrypoint: []string{common.DAEMON_PATH}},
		NetworkSettings: &container.NetworkSettings{
			Networks: map[string]*network.EndpointSettings{"bridge": {IPAddress: "127.0.0.1"}},
		},
	}, nil
}

func (f *oneContainerDocker) ContainerStart(context.Context, string, container.StartOptions) error {
	if f.onStart != nil {
		f.onStart()
	}
	if f.startErr != nil {
		return f.startErr
	}
	f.running = true
	return nil
}

func (f *oneContainerDocker) ContainerStop(context.Context, string, container.StopOptions) error {
	f.stops++
	f.running = false
	return nil
}

func (f *oneContainerDocker) ContainerWait(context.Context, string, container.WaitCondition) (<-chan container.WaitResponse, <-chan error) {
	ended := make(chan container.WaitResponse, 1)
	ended <- container.WaitResponse{}
	return ended, make(chan error)
}

func clientOf(f *oneContainerDocker, useSnapshotEntrypoint bool) *DockerClient {
	return &DockerClient{
		apiClient:              f,
		pullTracker:            &common.Tracker[string]{},
		logger:                 slog.New(slog.DiscardHandler),
		useSnapshotEntrypoint:  useSnapshotEntrypoint,
		sandboxStartTimeoutSec: 1,
		daemonStartTimeoutSec:  1,
	}
}

// A start that is reported as failed makes the API list the sandbox as errored. Nobody stops it there.
func TestStart_AFailedStartLeavesNothingRunning(t *testing.T) {
	for name, f := range map[string]*oneContainerDocker{
		"the start ran the container": {},
		"the container ran already":   {running: true},
		"nobody could look at it":     {running: true, unreadable: 1},
		"nor right afterwards":        {running: true, unreadable: 2},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := clientOf(f, false).Start(context.Background(), "sb-1", nil, nil); err == nil {
				t.Fatal("nothing answered, yet the start succeeded")
			}
			if f.running {
				t.Error("the start failed and the container runs on")
			}
		})
	}
}

func TestStart_AStartThatSucceedsStopsNothing(t *testing.T) {
	for _, running := range []bool{false, true} {
		f := &oneContainerDocker{running: running}
		if _, _, err := clientOf(f, true).Start(context.Background(), "sb-1", nil, nil); err != nil {
			t.Fatal(err)
		}
		if !f.running || f.stops != 0 {
			t.Errorf("running before %v: runs %v, stopped %d times", running, f.running, f.stops)
		}
	}
}

func TestStart_WhatDoesNotRunIsNotStopped(t *testing.T) {
	for name, f := range map[string]*oneContainerDocker{
		"no such container":        {gone: true},
		"Docker refuses the start": {startErr: errors.New("OCI runtime create failed")},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := clientOf(f, false).Start(context.Background(), "sb-1", nil, nil); err == nil {
				t.Fatal("the start succeeded")
			}
			if f.stops != 0 {
				t.Errorf("a stop was sent %d times for a container that does not run", f.stops)
			}
		})
	}
}

// The runner is being shut down: this start is not reported, and its job is carried out again.
func TestStart_AStartThatIsCutOffIsNotAFailedOne(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &oneContainerDocker{onStart: cancel}
	if _, _, err := clientOf(f, false).Start(ctx, "sb-1", nil, nil); err == nil {
		t.Fatal("the start succeeded")
	}
	if f.stops != 0 {
		t.Error("the container was stopped")
	}
}

func TestCreate_ThatFindsItsContainerRunningAndFailsLeavesNothingRunning(t *testing.T) {
	f := &oneContainerDocker{running: true}
	if _, _, err := clientOf(f, false).Create(context.Background(), dto.CreateSandboxDTO{Id: "sb-1"}); err == nil {
		t.Fatal("nothing answered, yet the create succeeded")
	}
	if f.running {
		t.Error("the create failed and the container runs on")
	}
}
