/*
 * Copyright 2025 Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

package executor

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	apiclient "github.com/daytonaio/daytona/libs/api-client-go"
)

// executorFor returns an executor whose API answers its nth question, counted from 1, by answer.
func executorFor(t *testing.T, answer func(n int, w http.ResponseWriter, body string)) (*Executor, *atomic.Int32) {
	t.Helper()
	asked := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/jobs/job-1/status" {
			t.Errorf("asked %s %s", r.Method, r.URL.Path)
		}
		answer(int(asked.Add(1)), w, string(body))
	}))
	t.Cleanup(srv.Close)

	cfg := apiclient.NewConfiguration()
	cfg.Servers = apiclient.ServerConfigurations{{URL: srv.URL}}
	return &Executor{log: slog.New(slog.DiscardHandler), client: apiclient.NewAPIClient(cfg)}, asked
}

// The API is away for two seconds, as when its container is replaced.
func TestUpdateJobStatus_TheResultOutlivesAnOutageOfTheAPI(t *testing.T) {
	for name, away := range map[string]func(w http.ResponseWriter){
		"nobody answers":        func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
		"its database is away":  func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) },
		"it cannot check a key": func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			back := time.Now().Add(2 * time.Second)
			taken := make(chan string, 1)
			e, _ := executorFor(t, func(_ int, w http.ResponseWriter, body string) {
				if time.Now().Before(back) {
					away(w)
					return
				}
				taken <- body
			})
			if err := e.updateJobStatus(context.Background(), "job-1", apiclient.JOBSTATUS_COMPLETED, nil, nil); err != nil {
				t.Fatal(err)
			}
			if body := <-taken; !strings.Contains(body, `"status":"COMPLETED"`) {
				t.Errorf("reported %s", body)
			}
		})
	}
}

func TestUpdateJobStatus_AnAnswerAboutTheReportIsFinal(t *testing.T) {
	for _, status := range []int{400, 403, 404, 409, 422} {
		e, asked := executorFor(t, func(_ int, w http.ResponseWriter, _ string) { w.WriteHeader(status) })
		if err := e.updateJobStatus(context.Background(), "job-1", apiclient.JOBSTATUS_FAILED, nil, nil); err == nil {
			t.Errorf("HTTP %d: no error", status)
		}
		if n := asked.Load(); n != 1 {
			t.Errorf("HTTP %d: asked %d times", status, n)
		}
	}
}

func TestUpdateJobStatus_EndsWithTheRunner(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	e, asked := executorFor(t, func(_ int, w http.ResponseWriter, _ string) {
		cancel()
		w.WriteHeader(http.StatusInternalServerError)
	})
	done := make(chan error, 1)
	go func() { done <- e.updateJobStatus(ctx, "job-1", apiclient.JOBSTATUS_COMPLETED, nil, nil) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still reporting after the runner has ended")
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("asked %d times", n)
	}
}
