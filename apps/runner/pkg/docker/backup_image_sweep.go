// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
)

const registryManifestAccept = "application/vnd.docker.distribution.manifest.v2+json," +
	"application/vnd.docker.distribution.manifest.list.v2+json," +
	"application/vnd.oci.image.manifest.v1+json," +
	"application/vnd.oci.image.index.v1+json"

type backupRegistryVerdict int

const (
	backupCopyComplete backupRegistryVerdict = iota
	backupRepositoryEmpty
	backupNoCopy
	backupUnclear
)

type backupImageSweepStats struct {
	lookedAt     int
	removed      int
	removedBytes int64
	keptNoCopy   int
	keptUnclear  int
	skippedBusy  int
	skippedInUse int
}

func (d *DockerClient) StartBackupImageSweep(ctx context.Context) {
	if d.backupImageSweepInterval <= 0 {
		return
	}
	firstDelay := d.backupImageSweepFirstDelay
	if firstDelay <= 0 {
		firstDelay = 5 * time.Minute
	}
	go func() {
		first := time.NewTimer(firstDelay)
		defer first.Stop()
		select {
		case <-ctx.Done():
			return
		case <-first.C:
			d.sweepBackupImages(ctx)
		}
		if d.backupImageSweepInterval <= 0 {
			return
		}
		ticker := time.NewTicker(d.backupImageSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				d.sweepBackupImages(ctx)
			}
		}
	}()
}

func (d *DockerClient) sweepBackupImages(ctx context.Context) {
	images, err := d.apiClient.ImageList(ctx, image.ListOptions{})
	if err != nil {
		d.logger.ErrorContext(ctx, "Backup image sweep failed to list images", "error", err)
		return
	}
	containers, err := d.apiClient.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		d.logger.ErrorContext(ctx, "Backup image sweep failed to list containers", "error", err)
		return
	}

	inUse := map[string]bool{}
	for _, c := range containers {
		if c.ImageID != "" {
			inUse[c.ImageID] = true
		}
		if c.Image != "" {
			inUse[c.Image] = true
		}
	}

	stats := backupImageSweepStats{}
	seen := map[string]bool{}
	for _, img := range images {
		ref, sandboxId, ok := backupTagOf(img)
		if !ok {
			continue
		}
		if inUse[img.ID] || inUse[ref] {
			continue
		}
		if seen[img.ID] {
			continue
		}
		seen[img.ID] = true
		stats.lookedAt++
		lock := d.backupImageLock(sandboxId)
		if !lock.TryLock() {
			stats.skippedBusy++
			continue
		}
		verdict, newestRegistryTag := d.registryHasUsableCopy(ctx, ref)
		if verdict == backupCopyComplete && newestRegistryTag < backupTagOfRef(ref) {
			verdict = backupUnclear
		}
		if verdict == backupCopyComplete || verdict == backupRepositoryEmpty {
			removeCtx, cancel := context.WithTimeout(ctx, d.backupImageRemoveTimeout)
			removed, removeErr := d.removeBackupImageLocked(removeCtx, sandboxId, ref)
			cancel()
			if removeErr != nil {
				d.logger.WarnContext(ctx, "Backup image sweep failed to remove a leftover image", "sandboxId", sandboxId, "image", ref, "error", removeErr)
				verdict = backupUnclear
			} else if !removed {
				stats.skippedInUse++
				lock.Unlock()
				continue
			} else {
				stats.removed++
				stats.removedBytes += img.Size
				d.backupImageVerdictsStore(sandboxId, "")
				lock.Unlock()
				continue
			}
		}
		switch verdict {
		case backupNoCopy:
			stats.keptNoCopy++
			d.backupImageVerdictsStore(sandboxId, "no_copy")
		default:
			stats.keptUnclear++
			d.backupImageVerdictsStore(sandboxId, "unclear")
		}
		lock.Unlock()
	}

	d.refreshBackupImageGauges(ctx)

	d.logger.InfoContext(ctx, "Backup image sweep finished",
		"lookedAt", stats.lookedAt,
		"removed", stats.removed,
		"removedBytes", stats.removedBytes,
		"keptNoCopy", stats.keptNoCopy,
		"keptUnclear", stats.keptUnclear,
		"skippedBusy", stats.skippedBusy,
		"skippedInUse", stats.skippedInUse,
	)
}

func backupTagOf(img image.Summary) (string, string, bool) {
	for _, tag := range img.RepoTags {
		if sandboxId, ok := backupImageSandboxId(tag); ok {
			return tag, sandboxId, true
		}
	}
	return "", "", false
}

func (d *DockerClient) backupImageVerdictsStore(sandboxId, state string) {
	d.backupImageLocksMutex.Lock()
	defer d.backupImageLocksMutex.Unlock()
	if d.backupImageRegistryVerdicts == nil {
		d.backupImageRegistryVerdicts = map[string]string{}
	}
	if state == "" {
		delete(d.backupImageRegistryVerdicts, sandboxId)
		return
	}
	d.backupImageRegistryVerdicts[sandboxId] = state
}

func registryRefParts(ref string) (string, string, bool) {
	slash := strings.Index(ref, "/")
	if slash == -1 {
		return "", "", false
	}
	host := ref[:slash]
	repo := ref[slash+1:]
	if idx := strings.LastIndex(repo, ":"); idx > strings.LastIndex(repo, "/") {
		repo = repo[:idx]
	}
	scheme := "https"
	if strings.Contains(host, ":") && !strings.HasSuffix(host, ":443") {
		scheme = "http"
	}
	return scheme + "://" + host, repo, true
}

type registryManifestBody struct {
	SchemaVersion int `json:"schemaVersion"`
	Config        struct {
		Digest string `json:"digest"`
	} `json:"config"`
	Layers []struct {
		Digest string `json:"digest"`
	} `json:"layers"`
	Manifests []struct {
		Digest string `json:"digest"`
	} `json:"manifests"`
}

func backupTagOfRef(imageRef string) string {
	if idx := strings.LastIndex(imageRef, ":"); idx > strings.LastIndex(imageRef, "/") {
		return imageRef[idx+1:]
	}
	return ""
}

func (d *DockerClient) registryHasUsableCopy(ctx context.Context, imageRef string) (backupRegistryVerdict, string) {
	askCtx, cancel := context.WithTimeout(ctx, d.backupImageRegistryTimeout)
	defer cancel()
	base, repo, ok := registryRefParts(imageRef)
	if !ok {
		return backupUnclear, ""
	}
	client := &http.Client{}

	status, body, err := registryRequest(askCtx, client, http.MethodGet, base+"/v2/"+repo+"/tags/list", "", nil)
	if err != nil {
		return backupUnclear, ""
	}
	switch {
	case status == http.StatusNotFound:
		return backupNoCopy, ""
	case status != http.StatusOK:
		return backupUnclear, ""
	}
	var tagsResponse struct {
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal(body, &tagsResponse); err != nil {
		return backupUnclear, ""
	}
	if len(tagsResponse.Tags) == 0 {
		return backupRepositoryEmpty, ""
	}
	sort.Strings(tagsResponse.Tags)
	newest := tagsResponse.Tags[len(tagsResponse.Tags)-1]
	return d.registryManifestComplete(askCtx, client, base, repo, newest), newest
}

func (d *DockerClient) registryManifestComplete(ctx context.Context, client *http.Client, base, repo, reference string) backupRegistryVerdict {
	status, body, err := registryRequest(ctx, client, http.MethodGet, base+"/v2/"+repo+"/manifests/"+reference, registryManifestAccept, nil)
	if err != nil || status != http.StatusOK {
		return backupUnclear
	}
	var manifest registryManifestBody
	if err := json.Unmarshal(body, &manifest); err != nil {
		return backupUnclear
	}
	if len(manifest.Manifests) > 0 {
		for _, child := range manifest.Manifests {
			childStatus, childBody, childErr := registryRequest(ctx, client, http.MethodGet, base+"/v2/"+repo+"/manifests/"+child.Digest, registryManifestAccept, nil)
			if childErr != nil || childStatus != http.StatusOK {
				return backupUnclear
			}
			var childManifest registryManifestBody
			if err := json.Unmarshal(childBody, &childManifest); err != nil {
				return backupUnclear
			}
			if !digestsPresent(ctx, client, base, repo, childManifest) {
				return backupUnclear
			}
		}
		return backupCopyComplete
	}
	if !digestsPresent(ctx, client, base, repo, manifest) {
		return backupUnclear
	}
	return backupCopyComplete
}

func digestsPresent(ctx context.Context, client *http.Client, base, repo string, manifest registryManifestBody) bool {
	digests := []string{manifest.Config.Digest}
	for _, layer := range manifest.Layers {
		digests = append(digests, layer.Digest)
	}
	for _, digest := range digests {
		if digest == "" {
			return false
		}
		status, _, err := registryRequest(ctx, client, http.MethodHead, base+"/v2/"+repo+"/blobs/"+digest, "", nil)
		if err != nil || status != http.StatusOK {
			return false
		}
	}
	return true
}

func registryRequest(ctx context.Context, client *http.Client, method, url, accept string, body io.Reader) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return 0, nil, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("reading registry response: %w", err)
	}
	return resp.StatusCode, data, nil
}
