// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"errors"
	"strings"
	"time"
)

var registryNotNowMarkers = []string{
	"method not allowed",
	"connection refused",
	"connection reset",
	"unexpected eof",
	"eof",
	"blob upload unknown",
	"unknown upload",
	" 502 ",
	" 503 ",
	" 504 ",
}

var registryUnreachableMarkers = []string{
	"connection refused",
	"connection reset",
	"unexpected eof",
	"eof",
}

func isContextOver(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func containsAnyMarker(err error, markers []string) bool {
	if err == nil || isContextOver(err) {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range markers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func isRegistryNotNow(err error) bool {
	return containsAnyMarker(err, registryNotNowMarkers)
}

func isRegistryUnreachable(err error) bool {
	return containsAnyMarker(err, registryUnreachableMarkers)
}

func retryUntilBudget(
	ctx context.Context,
	interval, budget time.Duration,
	notNow func(error) bool,
	onWaitStart func(err error),
	onWaitEnd func(attempts int, gaveUp bool),
	attempt func() error,
) error {
	budgetEnd := time.Time{}
	attempts := 0
	for {
		err := attempt()
		attempts++
		if err == nil {
			if attempts > 1 {
				onWaitEnd(attempts, false)
			}
			return nil
		}
		if !notNow(err) || ctx.Err() != nil {
			return err
		}
		if budgetEnd.IsZero() {
			budgetEnd = time.Now().Add(budget)
			onWaitStart(err)
		}
		if !time.Now().Before(budgetEnd) {
			onWaitEnd(attempts, true)
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}
