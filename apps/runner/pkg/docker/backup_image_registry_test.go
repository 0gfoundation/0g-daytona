// Copyright 2025 Daytona Platforms Inc.
// SPDX-License-Identifier: AGPL-3.0

package docker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const requiredManifestAcceptTypes = "application/vnd.docker.distribution.manifest.v2+json," +
	"application/vnd.docker.distribution.manifest.list.v2+json," +
	"application/vnd.oci.image.manifest.v1+json," +
	"application/vnd.oci.image.index.v1+json"

type testRegistryRepo struct {
	tags        []string
	deleted     bool
	unknown     bool
	hang        bool
	serverError bool
	missingBlob string
	onTagsList  func()
}

type testRegistry struct {
	server *httptest.Server
	mu     sync.Mutex
	repos  map[string]*testRegistryRepo
}

func newTestRegistry(t *testing.T) *testRegistry {
	t.Helper()
	reg := &testRegistry{repos: map[string]*testRegistryRepo{}}
	reg.server = httptest.NewServer(reg)
	t.Cleanup(reg.server.Close)
	return reg
}

func (r *testRegistry) host() string {
	return strings.TrimPrefix(r.server.URL, "http://")
}

func (r *testRegistry) setRepo(repo string, state *testRegistryRepo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	state.tags = append([]string{}, state.tags...)
	r.repos[repo] = state
}

func testManifestBody() string {
	return `{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json",` +
		`"config":{"mediaType":"application/vnd.docker.container.image.v1+json","digest":"sha256:` + strings.Repeat("a", 64) + `","size":100},` +
		`"layers":[{"mediaType":"application/vnd.docker.image.rootfs.diff.tar.gzip","digest":"sha256:` + strings.Repeat("b", 64) + `","size":2048}]}`
}

func acceptsAllManifestTypes(header http.Header) bool {
	accept := header.Get("Accept")
	for _, mediaType := range strings.Split(requiredManifestAcceptTypes, ",") {
		if !strings.Contains(accept, mediaType) && !strings.Contains(accept, "*/*") {
			return false
		}
	}
	return true
}

func (r *testRegistry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	path := req.URL.Path
	if !strings.HasPrefix(path, "/v2/") {
		http.NotFound(w, req)
		return
	}
	rest := strings.TrimPrefix(path, "/v2/")
	if strings.HasSuffix(rest, "/tags/list") {
		r.serveTagsList(w, req, strings.TrimSuffix(rest, "/tags/list"))
		return
	}
	if idx := strings.Index(rest, "/manifests/"); idx != -1 {
		r.serveManifest(w, req, rest[:idx])
		return
	}
	if idx := strings.Index(rest, "/blobs/"); idx != -1 {
		r.serveBlob(w, req, rest[:idx], rest[idx+len("/blobs/"):])
		return
	}
	http.NotFound(w, req)
}

func (r *testRegistry) serveTagsList(w http.ResponseWriter, req *http.Request, repo string) {
	r.mu.Lock()
	state, ok := r.repos[repo]
	hang := ok && state.hang
	onTagsList := func() {}
	if ok && state.onTagsList != nil {
		onTagsList = state.onTagsList
	}
	r.mu.Unlock()
	if !ok || state == nil {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"errors":[{"code":"NAME_UNKNOWN","message":"repository name not known to registry"}]}`)
		return
	}
	if hang {
		time.Sleep(750 * time.Millisecond)
	}
	if req.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	onTagsList()
	r.mu.Lock()
	defer r.mu.Unlock()
	if state.unknown {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"errors":[{"code":"NAME_UNKNOWN","message":"repository name not known to registry"}]}`)
		return
	}
	if state.serverError {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if state.deleted {
		fmt.Fprintf(w, `{"name":%q,"tags":null}`, repo)
		return
	}
	body, _ := json.Marshal(map[string]any{"name": repo, "tags": state.tags})
	w.Write(body)
}

func (r *testRegistry) serveManifest(w http.ResponseWriter, req *http.Request, repo string) {
	r.mu.Lock()
	state, ok := r.repos[repo]
	r.mu.Unlock()
	if !ok || state == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !acceptsAllManifestTypes(req.Header) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"errors":[{"code":"MANIFEST_UNKNOWN","message":"Accept header does not name the manifest type"}]}`)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
	fmt.Fprint(w, testManifestBody())
}

func (r *testRegistry) serveBlob(w http.ResponseWriter, req *http.Request, repo, digest string) {
	r.mu.Lock()
	state, ok := r.repos[repo]
	r.mu.Unlock()
	if !ok || state == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if state.missingBlob != "" && digest == state.missingBlob {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusOK)
}
