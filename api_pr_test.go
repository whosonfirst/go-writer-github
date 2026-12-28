package writer

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

type redirectTransport struct {
	target *url.URL
	next   http.RoundTripper
}

func (t *redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme = t.target.Scheme
	req.URL.Host = t.target.Host
	return t.next.RoundTrip(req)
}

// TestPullRequestWriterFork writes to a fork, in a user account, of a repository whose default branch is "master".
func TestPullRequestWriterFork(t *testing.T) {

	ctx := context.Background()

	requests := []string{}
	bodies := map[string]string{}
	create_ref_attempts := 0

	responses := map[string]string{
		"GET /user":                                        `{"login":"someone","name":"Some One"}`,
		"GET /repos/upstream/data":                         `{"default_branch":"master"}`,
		"POST /repos/upstream/data/forks":                  `{"name":"data"}`,
		"GET /repos/upstream/data/git/ref/heads/master":    `{"ref":"refs/heads/master","object":{"sha":"upstream-sha"}}`,
		"POST /repos/someone/data/git/refs":                `{"ref":"refs/heads/changes","object":{"sha":"upstream-sha"}}`,
		"POST /repos/someone/data/git/trees":               `{"sha":"tree-sha"}`,
		"GET /repos/someone/data/commits/upstream-sha":     `{"sha":"upstream-sha","commit":{}}`,
		"POST /repos/someone/data/git/commits":             `{"sha":"commit-sha"}`,
		"PATCH /repos/someone/data/git/refs/heads/changes": `{"ref":"refs/heads/changes"}`,
		"POST /repos/upstream/data/pulls":                  `{"html_url":"https://github.com/upstream/data/pull/1"}`,
	}

	server := httptest.NewServer(http.HandlerFunc(func(rsp http.ResponseWriter, req *http.Request) {

		key := req.Method + " " + req.URL.Path
		body, _ := io.ReadAll(req.Body)

		requests = append(requests, key)
		bodies[key] = string(body)

		if req.Header.Get("Authorization") != "Bearer s33kret" {
			rsp.WriteHeader(http.StatusUnauthorized)
			return
		}

		// The new fork is not ready the first time around.
		if key == "POST /repos/someone/data/git/refs" {

			create_ref_attempts++

			if create_ref_attempts == 1 {
				rsp.WriteHeader(http.StatusNotFound)
				return
			}
		}

		if v, ok := responses[key]; ok {
			rsp.Write([]byte(v))
			return
		}

		rsp.WriteHeader(http.StatusNotFound)
	}))

	defer server.Close()

	target, err := url.Parse(server.URL)

	if err != nil {
		t.Fatalf("Failed to parse server URL, %v", err)
	}

	default_transport := http.DefaultTransport
	default_delay := fork_retry_delay

	http.DefaultTransport = &redirectTransport{target: target, next: default_transport}
	fork_retry_delay = time.Millisecond

	defer func() {
		http.DefaultTransport = default_transport
		fork_retry_delay = default_delay
	}()

	q := url.Values{}
	q.Set("access_token_uri", "constant://?val=s33kret")
	q.Set("pr-owner", "someone")
	q.Set("pr-branch", "changes")
	q.Set("pr-title", "title")
	q.Set("pr-description", "description")
	q.Set("pr-ensure-repo", "true")

	wr, err := NewGitHubAPIPullRequestWriter(ctx, "githubapi-pr://upstream/data?"+q.Encode())

	if err != nil {
		t.Fatalf("Failed to create writer, %v", err)
	}

	pr_wr := wr.(*GitHubAPIPullRequestWriter)
	pr_wr.SetLogger(ctx, log.New(io.Discard, "", 0))

	_, err = wr.Write(ctx, "data/1.geojson", strings.NewReader("{}"))

	if err != nil {
		t.Fatalf("Failed to write, %v", err)
	}

	// Calling Flush and then Close must only commit once.

	err = wr.Flush(ctx)

	if err != nil {
		t.Fatalf("Failed to flush, %v", err)
	}

	err = wr.Close(ctx)

	if err != nil {
		t.Fatalf("Failed to close, %v", err)
	}

	if pr_wr.PullRequestURL() != "https://github.com/upstream/data/pull/1" {
		t.Fatalf("Unexpected pull request URL: '%s'", pr_wr.PullRequestURL())
	}

	commits := 0

	for _, r := range requests {
		if r == "POST /repos/someone/data/git/commits" {
			commits++
		}
	}

	if commits != 1 {
		t.Fatalf("Expected one commit, got %d", commits)
	}

	if strings.Contains(bodies["POST /repos/upstream/data/forks"], "organization") {
		t.Fatalf("Unexpected organization in fork request: %s", bodies["POST /repos/upstream/data/forks"])
	}

	if !strings.Contains(bodies["POST /repos/someone/data/git/refs"], `"sha":"upstream-sha"`) {
		t.Fatalf("Branch not created from upstream: %s", bodies["POST /repos/someone/data/git/refs"])
	}

	if slices.Contains(requests, "GET /repos/someone/data/git/ref/heads/master") {
		t.Fatalf("The fork's base branch should not be used")
	}

	if !strings.Contains(bodies["POST /repos/upstream/data/pulls"], `"base":"master"`) {
		t.Fatalf("Unexpected pull request: %s", bodies["POST /repos/upstream/data/pulls"])
	}
}
