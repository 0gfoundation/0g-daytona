// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

type fakeContainer struct {
	inspect container.InspectResponse
	listed  bool
	removed bool
}

type fakeImage struct {
	summary      image.Summary
	repoTags     []string
	present      bool
	size         int64
	removeErr    error
	removeCalled bool
	removeForce  []bool
}

type pushScript struct {
	errs []error
	body []string
}

type fakeApiClient struct {
	client.APIClient
	t *testing.T

	mu             sync.Mutex
	containers     map[string]*fakeContainer
	images         map[string]*fakeImage
	nextPushErrs   map[string]*pushScript
	nextPullErr    map[string][]error
	removeBlock    map[string]chan struct{}
	pullCalls      int
	pushCalls      map[string]int
	defaultPullErr error
	hangPush       map[string]*hangPushState
}

type hangPushState struct {
	calls    int
	ready    chan struct{}
	released chan struct{}
}

func (f *fakeApiClient) hangPushUntil(ref string, calls int) (chan struct{}, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := &hangPushState{calls: calls, ready: make(chan struct{}), released: make(chan struct{})}
	f.hangPush[ref] = state
	return state.ready, func() { close(state.released) }
}

func newFakeApiClient(t *testing.T) *fakeApiClient {
	return &fakeApiClient{
		t:            t,
		containers:   map[string]*fakeContainer{},
		images:       map[string]*fakeImage{},
		nextPushErrs: map[string]*pushScript{},
		nextPullErr:  map[string][]error{},
		removeBlock:  map[string]chan struct{}{},
		pushCalls:    map[string]int{},
		hangPush:     map[string]*hangPushState{},
	}
}

func (f *fakeApiClient) addContainer(id string, ct container.InspectResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.containers[id] = &fakeContainer{inspect: ct, listed: true}
}

func (f *fakeApiClient) addImage(ref string, size int64, repoTags ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.images[ref] = &fakeImage{
		summary:  image.Summary{ID: "sha256:" + ref, RepoTags: repoTags, Size: size},
		present:  true,
		size:     size,
		repoTags: repoTags,
	}
}

func (f *fakeApiClient) imagePresent(ref string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	img, ok := f.images[ref]
	return ok && img.present
}

func (f *fakeApiClient) imageRemoveCalls(ref string) (int, []bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	img, ok := f.images[ref]
	if !ok {
		return 0, nil
	}
	return len(img.removeForce), img.removeForce
}

func (f *fakeApiClient) holdImageRemoval(ref string) func() {
	f.mu.Lock()
	block := make(chan struct{})
	f.removeBlock[ref] = block
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		delete(f.removeBlock, ref)
		f.mu.Unlock()
		close(block)
	}
}

func (f *fakeApiClient) setPushScript(ref string, errs []error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextPushErrs[ref] = &pushScript{errs: errs}
}

func (f *fakeApiClient) pushCallCount(ref string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pushCalls[ref]
}

func (f *fakeApiClient) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ct, ok := f.containers[id]
	if !ok {
		return container.InspectResponse{}, errdefs.NotFound(fmt.Errorf("no such container: %s", id))
	}
	return ct.inspect, nil
}

func (f *fakeApiClient) ContainerInspectWithRaw(ctx context.Context, id string, getSize bool) (container.InspectResponse, []byte, error) {
	ct, err := f.ContainerInspect(ctx, id)
	return ct, nil, err
}

func (f *fakeApiClient) ContainerList(ctx context.Context, options container.ListOptions) ([]container.Summary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := []container.Summary{}
	for id, ct := range f.containers {
		if ct.inspect.Config == nil {
			continue
		}
		state := "exited"
		if ct.inspect.State != nil {
			switch ct.inspect.State.Status {
			case container.StateRunning:
				state = "running"
			case container.StateCreated:
				state = "created"
			}
		}
		result = append(result, container.Summary{
			ID:      id,
			ImageID: "sha256:" + ct.inspect.Config.Image,
			Image:   ct.inspect.Config.Image,
			State:   state,
		})
	}
	return result, nil
}

func (f *fakeApiClient) ContainerRemove(ctx context.Context, id string, options container.RemoveOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	ct, ok := f.containers[id]
	if !ok {
		return errdefs.NotFound(fmt.Errorf("no such container: %s", id))
	}
	ct.removed = true
	ct.listed = false
	delete(f.containers, id)
	return nil
}

func (f *fakeApiClient) ContainerCommit(ctx context.Context, id string, options container.CommitOptions) (container.CommitResponse, error) {
	if err := ctx.Err(); err != nil {
		return container.CommitResponse{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.containers[id]; !ok {
		return container.CommitResponse{}, errdefs.NotFound(fmt.Errorf("no such container: %s", id))
	}
	f.images[options.Reference] = &fakeImage{
		summary:  image.Summary{ID: "sha256:" + options.Reference, RepoTags: []string{options.Reference}},
		present:  true,
		size:     1024,
		repoTags: []string{options.Reference},
	}
	return container.CommitResponse{ID: "sha256:" + options.Reference}, nil
}

func (f *fakeApiClient) ImageInspect(ctx context.Context, ref string, opts ...client.ImageInspectOption) (image.InspectResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	img, ok := f.images[ref]
	if !ok || !img.present {
		return image.InspectResponse{}, errdefs.NotFound(fmt.Errorf("no such image: %s", ref))
	}
	return image.InspectResponse{ID: img.summary.ID, Architecture: "amd64"}, nil
}

func (f *fakeApiClient) ImageList(ctx context.Context, options image.ListOptions) ([]image.Summary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := []image.Summary{}
	for _, img := range f.images {
		if img.present {
			result = append(result, img.summary)
		}
	}
	return result, nil
}

func (f *fakeApiClient) ImagePush(ctx context.Context, ref string, options image.PushOptions) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.pushCalls[ref]++
	script, ok := f.nextPushErrs[ref]
	var err error
	var body string
	if ok {
		if len(script.errs) > 0 {
			err = script.errs[0]
			script.errs = script.errs[1:]
		} else {
			body = fmt.Sprintf(`{"status":"Pushed","id":"%s"}`, ref)
		}
	} else {
		body = fmt.Sprintf(`{"status":"Pushed","id":"%s"}`, ref)
	}
	hang, hangActive := f.hangPush[ref]
	if hangActive && hang.calls > 0 {
		hang.calls--
		ready := hang.ready
		released := hang.released
		f.mu.Unlock()
		close(ready)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-released:
			return nil, errors.New("push interrupted")
		}
	}
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewBufferString(body)), nil
}

func (f *fakeApiClient) ImagePull(ctx context.Context, ref string, options image.PullOptions) (io.ReadCloser, error) {
	f.mu.Lock()
	f.pullCalls++
	err := f.defaultPullErr
	script, ok := f.nextPullErr[ref]
	if ok {
		if len(script) > 0 {
			err = script[0]
			f.nextPullErr[ref] = script[1:]
		}
	}
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewBufferString(`{"status":"Downloaded"}`)), nil
}

func (f *fakeApiClient) ImageRemove(ctx context.Context, ref string, options image.RemoveOptions) ([]image.DeleteResponse, error) {
	f.mu.Lock()
	img, ok := f.images[ref]
	if !ok || !img.present {
		f.mu.Unlock()
		return nil, errdefs.NotFound(fmt.Errorf("no such image: %s", ref))
	}
	block, blocked := f.removeBlock[ref]
	removeErr := img.removeErr
	inUse := !options.Force && f.imageInUseLocked(ref)
	f.mu.Unlock()
	if blocked {
		<-block
	}
	if inUse {
		return nil, errdefs.Conflict(fmt.Errorf("conflict: cannot delete image %s because it is in use by a container", ref))
	}
	f.mu.Lock()
	img.removeCalled = true
	img.removeForce = append(img.removeForce, options.Force)
	wasPresent := img.present
	if wasPresent {
		untaggedOnly := len(img.repoTags) > 1
		if untaggedOnly {
			rest := []string{}
			for _, t := range img.repoTags {
				if t != ref {
					rest = append(rest, t)
				}
			}
			img.repoTags = rest
			img.summary.RepoTags = rest
		} else {
			img.present = false
		}
	}
	err := removeErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return []image.DeleteResponse{{Deleted: ref}}, nil
}

func (f *fakeApiClient) imageInUseLocked(ref string) bool {
	for _, ct := range f.containers {
		if ct.inspect.Config != nil && ct.inspect.Config.Image == ref {
			return true
		}
	}
	return false
}

func (f *fakeApiClient) NetworkInspect(ctx context.Context, name string, options network.InspectOptions) (network.Inspect, error) {
	return network.Inspect{}, errdefs.NotFound(fmt.Errorf("no such network: %s", name))
}

func (f *fakeApiClient) NetworkDisconnect(ctx context.Context, name, containerId string, force bool) error {
	return errdefs.NotFound(fmt.Errorf("no such network: %s", name))
}

func (f *fakeApiClient) NetworkRemove(ctx context.Context, name string) error {
	return errdefs.NotFound(fmt.Errorf("no such network: %s", name))
}

func (f *fakeApiClient) setRemoveError(ref string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if img, ok := f.images[ref]; ok {
		img.removeErr = err
	}
}

func (f *fakeApiClient) defaultPullError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.defaultPullErr = err
}
