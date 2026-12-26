/*
 * Copyright 2025 Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

package poller

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	apiclient "github.com/daytonaio/daytona/libs/api-client-go"
	runnerapiclient "github.com/daytonaio/runner/pkg/apiclient"
)

const (
	// retryDelay is the pause after the API could not be asked.
	retryDelay = 5 * time.Second

	// maxRefusedLists is how many times the API may answer the question for interrupted jobs
	// with an error before the runner goes on without them. While the API does not answer at
	// all, the runner keeps asking: polling would not work either.
	maxRefusedLists = 12
)

// JobExecutor carries out a job and reports its outcome to the API.
type JobExecutor interface {
	Execute(ctx context.Context, job *apiclient.Job)
}

type PollerServiceConfig struct {
	PollTimeout time.Duration
	PollLimit   int
	Logger      *slog.Logger
	Executor    JobExecutor
}

// Service handles job polling from the API
type Service struct {
	log         *slog.Logger
	pollTimeout time.Duration
	pollLimit   int
	retryDelay  time.Duration
	executor    JobExecutor
	client      *apiclient.APIClient
}

// NewService creates a new poller service
func NewService(cfg *PollerServiceConfig) (*Service, error) {
	apiClient, err := runnerapiclient.GetApiClient()
	if err != nil {
		return nil, fmt.Errorf("failed to create API client: %w", err)
	}

	return &Service{
		log:         cfg.Logger.With(slog.String("component", "poller")),
		pollTimeout: cfg.PollTimeout,
		pollLimit:   cfg.PollLimit,
		retryDelay:  retryDelay,
		executor:    cfg.Executor,
		client:      apiClient,
	}, nil
}

// Start takes up the jobs that an earlier run of this runner did not finish, then polls for new ones
func (s *Service) Start(ctx context.Context) {
	s.resumeInterruptedJobs(ctx)

	s.log.InfoContext(ctx, "Starting job poller")

	for {
		select {
		case <-ctx.Done():
			s.log.InfoContext(ctx, "Job poller stopped")
			return
		default:
			// Poll for jobs
			jobs, err := s.pollJobs(ctx)
			if err != nil {
				s.log.ErrorContext(ctx, "Failed to poll jobs", "error", err)
				// Wait a bit before retrying on error
				s.wait(ctx)
				continue
			}

			// Process jobs
			if len(jobs) > 0 {
				s.log.DebugContext(ctx, "Received jobs", "count", len(jobs))
				for _, job := range jobs {
					// Execute job in goroutine for parallel processing
					go s.executor.Execute(ctx, &job)
				}
			}
		}
	}
}

// resumeInterruptedJobs executes the jobs that were in progress when this runner was stopped.
//
// The API hands a job out once and nobody else works on it, so a job that is not taken up here
// blocks its sandbox until the API gives up on it (10 to 120 minutes). When a whole machine
// starts, the runner is up before the API, so one try is not enough.
//
// Polling begins only afterwards: a job polled in the meantime is in progress too and would be
// executed twice.
func (s *Service) resumeInterruptedJobs(ctx context.Context) {
	for refused := 0; ctx.Err() == nil; {
		jobs, answered, err := s.listInterruptedJobs(ctx)
		if err == nil {
			if len(jobs) == 0 {
				s.log.InfoContext(ctx, "No IN_PROGRESS jobs found")
				return
			}
			s.log.InfoContext(ctx, "Found IN_PROGRESS jobs", "count", len(jobs))
			for _, job := range jobs {
				go s.executor.Execute(ctx, &job)
			}
			return
		}

		if answered {
			refused++
		}
		if refused >= maxRefusedLists {
			s.log.ErrorContext(ctx, "Failed to fetch IN_PROGRESS jobs, going on without them", "error", err)
			return
		}

		s.log.WarnContext(ctx, "Failed to fetch IN_PROGRESS jobs, asking again", "error", err)
		s.wait(ctx)
	}
}

// listInterruptedJobs returns every job of this runner that is in progress. All pages are read
// before the first job is executed, because each job that ends moves the pages. answered tells
// whether the API was there when an error is returned.
func (s *Service) listInterruptedJobs(ctx context.Context) (jobs []apiclient.Job, answered bool, err error) {
	for page := float32(1); ; page++ {
		list, resp, err := s.client.JobsAPI.ListJobs(ctx).Status(apiclient.JOBSTATUS_IN_PROGRESS).Page(page).Execute()
		if err != nil {
			return nil, resp != nil, err
		}
		if list == nil || len(list.Items) == 0 {
			return jobs, true, nil
		}
		jobs = append(jobs, list.Items...)
		if page >= list.TotalPages {
			return jobs, true, nil
		}
	}
}

func (s *Service) wait(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(s.retryDelay):
	}
}

// pollJobs polls the API for pending jobs
func (s *Service) pollJobs(ctx context.Context) ([]apiclient.Job, error) {
	// Build poll request
	timeout := float32(s.pollTimeout.Seconds())
	limit := float32(s.pollLimit)

	req := s.client.JobsAPI.PollJobs(ctx).
		Timeout(timeout).
		Limit(limit)

	// Execute poll request
	resp, httpResp, err := req.Execute()
	if err != nil {
		// Check if it's a timeout (expected for long polling)
		if httpResp != nil && httpResp.StatusCode == 408 {
			// Timeout is normal for long polling, just return empty
			return []apiclient.Job{}, nil
		}
		return nil, err
	}

	if resp == nil {
		return []apiclient.Job{}, nil
	}

	return resp.GetJobs(), nil
}
