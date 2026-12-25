// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/daytonaio/runner/pkg/models/enums"
)

func TestIsRegistryNotNow(t *testing.T) {
	notNow := []string{
		"unknown: Method not allowed",
		"dial tcp 172.0.2.1:6000: connect: connection refused",
		"read: connection reset by peer",
		"write: connection reset by peer",
		"unexpected EOF",
		"EOF",
		"blob upload unknown",
		"unknown upload",
		"error parsing HTTP 502 response body: invalid character",
		"error parsing HTTP 503 response body: invalid character",
		"error parsing HTTP 504 response body: invalid character",
	}
	for _, text := range notNow {
		if !isRegistryNotNow(errors.New(text)) {
			t.Errorf("isRegistryNotNow(%q) = false, want true", text)
		}
	}
	now := []string{
		"denied: requested access to the resource is denied",
		"unauthorized: authentication required",
		"pull access denied for registry:6000/daytona/backup-x, repository does not exist",
		"manifest unknown",
		"no such image",
	}
	for _, text := range now {
		if isRegistryNotNow(errors.New(text)) {
			t.Errorf("isRegistryNotNow(%q) = true, want false", text)
		}
	}
	if isRegistryNotNow(fmt.Errorf("push: %w", context.Canceled)) {
		t.Error("a cancelled context must never be a not-now error")
	}
	if isRegistryNotNow(fmt.Errorf("push: %w", context.DeadlineExceeded)) {
		t.Error("a timed-out context must never be a not-now error")
	}
}

func TestIsRegistryUnreachable(t *testing.T) {
	unreachable := []string{
		"dial tcp 172.0.2.1:6000: connect: connection refused",
		"read: connection reset by peer",
		"unexpected EOF",
		"EOF",
	}
	for _, text := range unreachable {
		if !isRegistryUnreachable(errors.New(text)) {
			t.Errorf("isRegistryUnreachable(%q) = false, want true", text)
		}
	}
	notUnreachable := []string{
		"unknown: Method not allowed",
		"error parsing HTTP 503 response body",
		"pull access denied, repository does not exist",
	}
	for _, text := range notUnreachable {
		if isRegistryUnreachable(errors.New(text)) {
			t.Errorf("isRegistryUnreachable(%q) = true, want false", text)
		}
	}
	if isRegistryUnreachable(fmt.Errorf("pull: %w", context.Canceled)) {
		t.Error("a cancelled context must never be unreachable")
	}
}

func TestPushImageRetriesUntilRegistryAccepts(t *testing.T) {
	api := newFakeApiClient(t)
	d, _ := newTestDockerClient(t, api)
	d.pushRetryInterval = 10 * time.Millisecond
	d.pushRetryBudget = time.Second
	api.setPushScript(testBackupRef, []error{
		errors.New("unknown: Method not allowed"),
		errors.New("unknown: Method not allowed"),
	})

	err := d.PushImage(context.Background(), testBackupRef, nil)

	if err != nil {
		t.Fatalf("expected the push to succeed after retries, got %v", err)
	}
	if calls := api.pushCallCount(testBackupRef); calls != 3 {
		t.Errorf("push attempted %d times, want 3", calls)
	}
}

func TestPushImageReturnsOtherErrorsAtOnce(t *testing.T) {
	api := newFakeApiClient(t)
	d, _ := newTestDockerClient(t, api)
	d.pushRetryInterval = 10 * time.Millisecond
	d.pushRetryBudget = time.Second
	api.setPushScript(testBackupRef, []error{errors.New("denied: requested access to the resource is denied")})

	err := d.PushImage(context.Background(), testBackupRef, nil)

	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("expected the denied error at once, got %v", err)
	}
	if calls := api.pushCallCount(testBackupRef); calls != 1 {
		t.Errorf("push attempted %d times, want 1", calls)
	}
}

func TestPushImageGivesUpAfterBudget(t *testing.T) {
	api := newFakeApiClient(t)
	d, _ := newTestDockerClient(t, api)
	d.pushRetryInterval = 10 * time.Millisecond
	d.pushRetryBudget = 40 * time.Millisecond
	script := make([]error, 0, 64)
	for i := 0; i < 64; i++ {
		script = append(script, errors.New("unknown: Method not allowed"))
	}
	api.setPushScript(testBackupRef, script)

	err := d.PushImage(context.Background(), testBackupRef, nil)

	if err == nil || !strings.Contains(err.Error(), "Method not allowed") {
		t.Fatalf("expected the last error after the budget, got %v", err)
	}
	calls := api.pushCallCount(testBackupRef)
	if calls < 2 || calls > 8 {
		t.Errorf("push attempted %d times, budget should have stopped it sooner", calls)
	}
}

func TestPushImageContextEndsWhileWaiting(t *testing.T) {
	api := newFakeApiClient(t)
	d, _ := newTestDockerClient(t, api)
	d.pushRetryInterval = 100 * time.Millisecond
	d.pushRetryBudget = 5 * time.Second
	script := make([]error, 0, 8)
	for i := 0; i < 8; i++ {
		script = append(script, errors.New("unknown: Method not allowed"))
	}
	api.setPushScript(testBackupRef, script)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- d.PushImage(ctx, testBackupRef, nil)
	}()

	waitForResult(t, func() bool { return api.pushCallCount(testBackupRef) >= 1 }, "first push attempt")
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected context.Canceled at once, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("push did not return when the context ended during the wait")
	}
}

func TestPushImageLogsWaitingOnce(t *testing.T) {
	api := newFakeApiClient(t)
	d, buf := newTestDockerClient(t, api)
	d.pushRetryInterval = 10 * time.Millisecond
	d.pushRetryBudget = time.Second
	api.setPushScript(testBackupRef, []error{
		errors.New("unknown: Method not allowed"),
		errors.New("unknown: Method not allowed"),
		errors.New("unknown: Method not allowed"),
	})

	if err := d.PushImage(context.Background(), testBackupRef, nil); err != nil {
		t.Fatalf("push should succeed, got %v", err)
	}

	log := buf.String()
	if got := strings.Count(log, "registry is not ready for the push"); got != 1 {
		t.Errorf("wait-start log line appeared %d times, want 1", got)
	}
	if got := strings.Count(log, "pushed after waiting for the registry"); got != 1 {
		t.Errorf("wait-end log line appeared %d times, want 1", got)
	}
	if !strings.Contains(log, "Image pushed successfully") {
		t.Errorf("the first-try success line must still be logged: %s", log)
	}
}

func TestCreateBackupRetriedPushKeepsStateCompleted(t *testing.T) {
	api := newFakeApiClient(t)
	api.addContainer(testSandboxId, stoppedContainer("registry:6000/daytona/daytona-snap:latest"))
	d, _ := newTestDockerClient(t, api)
	d.pushRetryInterval = 10 * time.Millisecond
	d.pushRetryBudget = time.Second
	api.setPushScript(testBackupRef, []error{
		errors.New("unknown: Method not allowed"),
		errors.New("unknown: Method not allowed"),
	})

	err := d.CreateBackup(context.Background(), testSandboxId, backupTestBackupDto())
	if err != nil {
		t.Fatalf("expected the backup to succeed, got %v", err)
	}

	info, err := d.backupInfoCache.Get(context.Background(), testSandboxId)
	if err != nil {
		t.Fatalf("backup info cache read failed: %v", err)
	}
	if info.State != enums.BackupStateCompleted {
		t.Errorf("backup state = %s, want %s", info.State, enums.BackupStateCompleted)
	}
	if api.imagePresent(testBackupRef) {
		t.Errorf("committed backup image %s must be removed", testBackupRef)
	}
}

func TestPullImageRetriesConnectionRefused(t *testing.T) {
	api := newFakeApiClient(t)
	pullRef := "registry:6000/daytona/daytona-snap:latest"
	api.addImage(pullRef, 512, pullRef)
	d, _ := newTestDockerClient(t, api)
	d.pullRetryInterval = 5 * time.Millisecond
	d.pullRetryBudget = 200 * time.Millisecond
	api.nextPullErr[pullRef] = []error{
		fmt.Errorf("dial tcp 172.0.2.1:6000: connect: connection refused"),
		fmt.Errorf("dial tcp 172.0.2.1:6000: connect: connection refused"),
	}

	_, err := d.PullImage(context.Background(), pullRef, nil, nil)

	if err != nil {
		t.Fatalf("expected the pull to succeed after retries, got %v", err)
	}
	if api.pullCalls != 3 {
		t.Errorf("pull attempted %d times, want 3", api.pullCalls)
	}
}

func TestPullImageReturnsOtherErrorsAtOnce(t *testing.T) {
	api := newFakeApiClient(t)
	pullRef := "registry:6000/daytona/daytona-snap:latest"
	d, _ := newTestDockerClient(t, api)
	d.pullRetryInterval = 5 * time.Millisecond
	d.pullRetryBudget = 200 * time.Millisecond
	api.nextPullErr[pullRef] = []error{fmt.Errorf("pull access denied for %s, repository does not exist", pullRef)}

	_, err := d.PullImage(context.Background(), pullRef, nil, nil)

	if err == nil || !strings.Contains(err.Error(), "pull access denied") {
		t.Fatalf("expected the access error at once, got %v", err)
	}
	if api.pullCalls != 1 {
		t.Errorf("pull attempted %d times, want 1", api.pullCalls)
	}
}

func TestPullImageGivesUpAfterBudget(t *testing.T) {
	api := newFakeApiClient(t)
	pullRef := "registry:6000/daytona/daytona-snap:latest"
	d, _ := newTestDockerClient(t, api)
	d.pullRetryInterval = 5 * time.Millisecond
	d.pullRetryBudget = 30 * time.Millisecond
	script := make([]error, 0, 64)
	for i := 0; i < 64; i++ {
		script = append(script, fmt.Errorf("dial tcp 172.0.2.1:6000: connect: connection refused"))
	}
	api.nextPullErr[pullRef] = script

	_, err := d.PullImage(context.Background(), pullRef, nil, nil)

	if err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("expected the last error after the budget, got %v", err)
	}
	if api.pullCalls < 2 || api.pullCalls > 8 {
		t.Errorf("pull attempted %d times, budget should have stopped it sooner", api.pullCalls)
	}
}
