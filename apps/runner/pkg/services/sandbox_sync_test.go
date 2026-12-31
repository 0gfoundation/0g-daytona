// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package services

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apiclient "github.com/daytonaio/daytona/libs/api-client-go"
	"github.com/daytonaio/runner/pkg/docker"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/client"
)

// aDocker has the container of sandbox sb-1.
type aDocker struct {
	client.APIClient
	inspect func() (container.State, error)
	onList  func()
}

func (h *aDocker) Info(context.Context) (system.Info, error) { return system.Info{}, nil }

func (h *aDocker) ContainerList(context.Context, container.ListOptions) ([]container.Summary, error) {
	if h.onList != nil {
		h.onList()
	}
	return []container.Summary{{Names: []string{"/sb-1"}}}, nil
}

func (h *aDocker) ContainerInspect(_ context.Context, id string) (container.InspectResponse, error) {
	state, err := h.inspect()
	return container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: id, State: &state}}, err
}

func ended(code int) (container.State, error) {
	return container.State{Status: container.StateExited, ExitCode: code}, nil
}

// syncWith compares once with an API that lists sb-1 as started when listed says so, and returns what was reported.
func syncWith(t *testing.T, h *aDocker, listed func() bool) []string {
	t.Helper()
	var reports []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			body, _ := io.ReadAll(r.Body)
			if !strings.HasSuffix(r.URL.Path, "/sb-1/state") {
				t.Errorf("reported at %s", r.URL.Path)
			}
			reports = append(reports, strings.TrimSpace(string(body)))
			return
		}
		list := []map[string]any{}
		if listed() {
			list = append(list, map[string]any{
				"id": "sb-1", "organizationId": "o", "name": "sb-1", "user": "u", "env": map[string]string{},
				"labels": map[string]string{}, "public": false, "networkBlockAll": false, "target": "t", "cpu": 1,
				"gpu": 0, "memory": 1, "disk": 1, "toolboxProxyUrl": "x", "state": "started", "desiredState": "started",
			})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(list) //nolint:errcheck
	}))
	defer srv.Close()

	d, err := docker.NewDockerClient(context.Background(), docker.DockerClientConfig{
		ApiClient: h, Logger: slog.New(slog.DiscardHandler), InterSandboxNetworkEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := apiclient.NewConfiguration()
	cfg.Servers = apiclient.ServerConfigurations{{URL: srv.URL}}
	s := NewSandboxSyncService(SandboxSyncServiceConfig{Logger: slog.New(slog.DiscardHandler), Docker: d, Interval: time.Hour})
	s.client = apiclient.NewAPIClient(cfg)
	if err := s.PerformSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	return reports
}

func always() bool { return true }

func TestPerformSync_AContainerThatEndedIsReportedAsStopped(t *testing.T) {
	for _, code := range []int{0, 1, 2, 137, 139, 143, 255} {
		h := &aDocker{inspect: func() (container.State, error) { return ended(code) }}
		if got := syncWith(t, h, always); len(got) != 1 || got[0] != `{"state":"stopped"}` {
			t.Errorf("exit code %d: reported %v", code, got)
		}
	}
}

func TestPerformSync_WhatRunsOrCannotBeReadIsNotReported(t *testing.T) {
	for name, inspect := range map[string]func() (container.State, error){
		"runs": func() (container.State, error) {
			return container.State{Status: container.StateRunning, Running: true}, nil
		},
		"cannot be read": func() (container.State, error) {
			return container.State{}, errors.New("Cannot connect to the Docker daemon")
		},
	} {
		if got := syncWith(t, &aDocker{inspect: inspect}, always); len(got) != 0 {
			t.Errorf("%s: reported %v", name, got)
		}
	}
}

// A start ends while the two sides are compared: first the container runs, then the API knows it.
func TestPerformSync_ASandboxThatJustStartedIsNotReportedAsStopped(t *testing.T) {
	apiKnows, runs := false, false
	h := &aDocker{inspect: func() (container.State, error) {
		if !runs {
			// The start is over right after this look at the container.
			runs, apiKnows = true, true
			return ended(137)
		}
		return container.State{Status: container.StateRunning, Running: true}, nil
	}}
	if got := syncWith(t, h, func() bool { return apiKnows }); len(got) != 0 {
		t.Errorf("the sandbox runs and was reported as %v", got)
	}
}
