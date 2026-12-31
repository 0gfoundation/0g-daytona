/*
 * Copyright 2025 Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

package poller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	apiclient "github.com/daytonaio/daytona/libs/api-client-go"
)

// jobsAPI is the API's side of the two routes: it hands a waiting job out once and lists what is
// in progress, a page at a time. down and refusing count how many requests go wrong first.
type jobsAPI struct {
	mu         sync.Mutex
	down       int
	refusing   int
	pageSize   int
	inProgress []string
	waiting    []string
	asked      []string
}

func (a *jobsAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, r.URL.Path)

	if a.down > 0 {
		a.down--
		return nil, errors.New("connect: connection refused")
	}
	if a.refusing > 0 && r.URL.Path == "/jobs" {
		a.refusing--
		return a.answer(http.StatusServiceUnavailable, map[string]any{"message": "not ready"})
	}

	switch r.URL.Path {
	case "/jobs":
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		page = max(page, 1)
		from := min((page-1)*a.pageSize, len(a.inProgress))
		to := min(from+a.pageSize, len(a.inProgress))
		pages := (len(a.inProgress) + a.pageSize - 1) / a.pageSize
		return a.answer(http.StatusOK, map[string]any{
			"items": jobs("IN_PROGRESS", a.inProgress[from:to]),
			"total": len(a.inProgress), "page": page, "totalPages": pages,
		})
	case "/jobs/poll":
		handed := a.waiting
		a.waiting = nil
		a.inProgress = append(a.inProgress, handed...)
		if len(handed) == 0 {
			return a.answer(http.StatusRequestTimeout, map[string]any{"message": "nothing to do"})
		}
		return a.answer(http.StatusOK, map[string]any{"jobs": jobs("IN_PROGRESS", handed)})
	}
	return a.answer(http.StatusNotFound, map[string]any{"message": r.URL.Path})
}

func (a *jobsAPI) answer(status int, body any) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	reader, writer := io.Pipe()
	go func() {
		_, _ = writer.Write(b)
		_ = writer.Close()
	}()
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d", status),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       reader,
	}, nil
}

func (a *jobsAPI) finish(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.inProgress = slices.DeleteFunc(slices.Clone(a.inProgress), func(j string) bool { return j == id })
}

func (a *jobsAPI) polls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, path := range a.asked {
		if path == "/jobs/poll" {
			n++
		}
	}
	return n
}

func jobs(status string, ids []string) []map[string]any {
	list := []map[string]any{}
	for _, id := range ids {
		list = append(list, map[string]any{
			"id": id, "type": "DESTROY_SANDBOX", "status": status,
			"resourceType": "SANDBOX", "resourceId": "sandbox-" + id, "createdAt": "2026-01-01T00:00:00Z",
		})
	}
	return list
}

// carriedOut notes each job it gets and reports it finished, as the executor does.
type carriedOut struct {
	mu  sync.Mutex
	api *jobsAPI
	ids []string
}

func (c *carriedOut) Execute(_ context.Context, job *apiclient.Job) {
	c.mu.Lock()
	c.ids = append(c.ids, job.GetId())
	c.mu.Unlock()
	c.api.finish(job.GetId())
}

func (c *carriedOut) list() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := slices.Clone(c.ids)
	slices.Sort(ids)
	return ids
}

func startPoller(t *testing.T, api *jobsAPI) *carriedOut {
	t.Helper()
	if api.pageSize == 0 {
		api.pageSize = 100
	}
	config := apiclient.NewConfiguration()
	config.Servers = apiclient.ServerConfigurations{{URL: "http://api"}}
	config.HTTPClient = &http.Client{Transport: api}

	done := &carriedOut{api: api}
	service := &Service{
		log:         slog.New(slog.DiscardHandler),
		pollTimeout: time.Second,
		pollLimit:   10,
		retryDelay:  time.Millisecond,
		executor:    done,
		client:      apiclient.NewAPIClient(config),
	}
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		service.Start(ctx)
	}()
	t.Cleanup(func() {
		stop()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			t.Error("the poller goes on after its context has ended")
		}
	})
	return done
}

func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if holds() {
			return
		}
	}
	t.Fatalf("not within ten seconds: %s", what)
}

func TestInterruptedJobsAreTakenUpWhenTheAPIComesLater(t *testing.T) {
	api := &jobsAPI{down: 3 * maxRefusedLists, inProgress: []string{"a", "b"}}
	done := startPoller(t, api)

	eventually(t, "both interrupted jobs are executed", func() bool { return len(done.list()) == 2 })
	eventually(t, "the runner polls for new jobs", func() bool { return api.polls() > 3 })
	if got := done.list(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("executed %v, want a and b once each", got)
	}
}

func TestAJobThatWaitsIsNotExecutedTwice(t *testing.T) {
	api := &jobsAPI{down: 3, inProgress: []string{"old"}, waiting: []string{"new"}}
	done := startPoller(t, api)

	eventually(t, "the old and the new job are executed", func() bool { return len(done.list()) >= 2 })
	eventually(t, "the runner polls again", func() bool { return api.polls() > 3 })
	if got := done.list(); !slices.Equal(got, []string{"new", "old"}) {
		t.Fatalf("executed %v, want each job once", got)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if first := slices.Index(api.asked, "/jobs/poll"); first < 4 {
		t.Fatalf("polled before the interrupted jobs were known: %v", api.asked[:first+1])
	}
}

func TestEveryPageOfInterruptedJobsIsRead(t *testing.T) {
	api := &jobsAPI{pageSize: 2}
	want := []string{}
	for i := range 7 {
		want = append(want, fmt.Sprintf("job-%d", i))
	}
	api.inProgress = slices.Clone(want)
	done := startPoller(t, api)

	eventually(t, "all seven jobs are executed", func() bool { return len(done.list()) >= len(want) })
	if got := done.list(); !slices.Equal(got, want) {
		t.Fatalf("executed %v, want %v", got, want)
	}
}

func TestARefusedListDoesNotKeepTheRunnerFromNewJobs(t *testing.T) {
	api := &jobsAPI{refusing: 1 << 20, inProgress: []string{"old"}, waiting: []string{"new"}}
	done := startPoller(t, api)

	eventually(t, "the new job is executed", func() bool { return slices.Contains(done.list(), "new") })
	api.mu.Lock()
	defer api.mu.Unlock()
	if asked := slices.Index(api.asked, "/jobs/poll"); asked != maxRefusedLists {
		t.Fatalf("asked %d times for the interrupted jobs, want %d", asked, maxRefusedLists)
	}
}

func TestTheRunnerCanBeStoppedWhileTheAPIIsAway(t *testing.T) {
	api := &jobsAPI{down: 1 << 30, inProgress: []string{"a"}}
	done := startPoller(t, api)
	eventually(t, "it asks more than once", func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		return len(api.asked) > 3
	})
	if got := done.list(); len(got) != 0 {
		t.Fatalf("executed %v without an answer of the API", got)
	}
}
