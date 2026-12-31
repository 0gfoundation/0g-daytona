// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
)

// Another loopback address than that of oneContainerDocker, whose tests need silence on the daemon's port.
const answeringIP = "127.0.0.2"

type answeringDocker struct{ oneContainerDocker }

func (f *answeringDocker) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	c, err := f.oneContainerDocker.ContainerInspect(ctx, id)
	c.NetworkSettings.Networks["bridge"].IPAddress = answeringIP
	return c, err
}

// What answers on the daemon's port is a program of the sandbox. The runner does not go where that points.
func TestTheRunnerDoesNotFollowASandbox(t *testing.T) {
	var asked atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		json.NewEncoder(w).Encode(daemonVersionResponse{Version: "elsewhere"})
	}))
	defer elsewhere.Close()

	var pointsElsewhere atomic.Bool
	told := make(chan struct{}, 1)
	l, err := net.Listen("tcp", answeringIP+":2280")
	if err != nil {
		t.Fatal(err)
	}
	sandbox := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/init" || pointsElsewhere.Load() {
			http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
			if r.URL.Path == "/init" {
				told <- struct{}{}
			}
			return
		}
		json.NewEncoder(w).Encode(daemonVersionResponse{Version: "its own"})
	})}
	go sandbox.Serve(l)
	defer sandbox.Close()

	d := clientOf(nil, false)
	d.apiClient = &answeringDocker{oneContainerDocker{running: true}}
	d.initializeDaemonTelemetry = true
	ctx := context.Background()

	if v, err := d.GetDaemonVersion(ctx, "sb-1"); err != nil || v != "its own" {
		t.Fatalf("the daemon's version: %q %v", v, err)
	}
	token := "of-the-sandbox"
	if v, err := d.waitForDaemonRunning(ctx, answeringIP, &token); err != nil || v != "its own" {
		t.Fatalf("a daemon that answers: %q %v", v, err)
	}
	select {
	case <-told:
	case <-time.After(5 * time.Second):
		t.Fatal("the daemon was not told its token")
	}
	time.Sleep(200 * time.Millisecond)

	pointsElsewhere.Store(true)
	if v, err := d.GetDaemonVersion(ctx, "sb-1"); err == nil {
		t.Errorf("a version from elsewhere: %q", v)
	}
	if v, err := d.waitForDaemonRunning(ctx, answeringIP, nil); err == nil {
		t.Errorf("a daemon is taken for ready by an answer from elsewhere: %q", v)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the runner went where the sandbox pointed, %d times", n)
	}
}
