package writer

/*

go test -v -run TestAPIWriter -writer-uri 'githubapi-branch://sfomuseum-data/sfomuseum-data-test-2021?to-branch={prefix}-test&access_token={ACCESS_TOKEN}&author=thisisaaronland&email=thisisaaronland@localhost' -uri debug/test2.txt

*/

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/whosonfirst/go-ioutil"
	"github.com/whosonfirst/go-writer/v3"
	"golang.org/x/oauth2"
)

var writer_uri = flag.String("writer-uri", "", "A valid githubapi:// (go-writer-github) URI.")
var uri = flag.String("uri", "", "The URI to write your file to.")

func TestAPIWriter(t *testing.T) {

	ctx := context.Background()

	if *writer_uri == "" {
		slog.Info("-writer-uri flag is empty, skipping test.")
		t.Skip()
	}

	if *uri == "" {
		slog.Info("-uri flag is empty, skipping test.")
		t.Skip()
	}

	wr, err := writer.NewWriter(ctx, *writer_uri)

	if err != nil {
		t.Fatalf("Failed to create writer, %v", err)
	}

	now := time.Now()
	msg := fmt.Sprintf("This is a test: %v", now)

	br := strings.NewReader(msg)
	fh, err := ioutil.NewReadSeekCloser(br)

	if err != nil {
		t.Fatalf("Failed to create new io.ReadSeekCloser, %v", err)
	}

	_, err = wr.Write(ctx, *uri, fh)

	if err != nil {
		t.Fatalf("Failed to write %s, %v", *uri, err)
	}

	err = wr.Close(ctx)

	if err != nil {
		t.Fatalf("Failed to close writer, %v", err)
	}
}

type apiTransport func(*http.Request) (*http.Response, error)

func (f apiTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGitHubAPIWriterBranch(t *testing.T) {
	for _, tt := range []struct {
		name       string
		target     string
		refStatus  int
		wantBranch string
		wantError  bool
	}{
		{"missing", "&to-branch=work/topic", http.StatusNotFound, "work/topic", false},
		{"existing", "&to-branch=work/topic", http.StatusOK, "work/topic", false},
		{"forbidden", "&to-branch=work/topic", http.StatusForbidden, "work/topic", true},
		{"no target", "", 0, "release", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var checked, created, written bool
			transport := apiTransport(func(req *http.Request) (*http.Response, error) {
				status, body := http.StatusOK, "{}"
				switch req.Method + " " + req.URL.Path {
				case "GET /user":
					body = `{"login":"tester"}`
				case "GET /repos/org/repo/git/ref/heads/work/topic":
					if checked {
						t.Fatal("Repeated branch lookup")
					}
					checked = true
					status = tt.refStatus
				case "GET /repos/org/repo/git/ref/heads/release":
					if !checked || tt.refStatus != http.StatusNotFound {
						t.Fatal("Unexpected base branch lookup")
					}
					body = `{"object":{"sha":"base-commit"}}`
				case "POST /repos/org/repo/git/refs":
					if created {
						t.Fatal("Repeated branch creation")
					}
					var ref struct{ Ref, SHA string }
					if err := json.NewDecoder(req.Body).Decode(&ref); err != nil {
						t.Fatal(err)
					}
					if ref.Ref != "refs/heads/work/topic" || ref.SHA != "base-commit" {
						t.Fatalf("Unexpected ref: %+v", ref)
					}
					created = true
					status = http.StatusCreated
				case "GET /repos/org/repo/contents/file.txt":
					if req.URL.Query().Get("ref") != tt.wantBranch || (tt.refStatus == http.StatusNotFound && !created) {
						t.Fatalf("Unexpected contents lookup: %s", req.URL)
					}
					body = `{"sha":"existing-file"}`
				case "PUT /repos/org/repo/contents/file.txt":
					var file struct{ Branch, SHA string }
					if err := json.NewDecoder(req.Body).Decode(&file); err != nil {
						t.Fatal(err)
					}
					if file.Branch != tt.wantBranch || file.SHA != "existing-file" {
						t.Fatalf("Unexpected update: %+v", file)
					}
					written = true
				default:
					t.Fatalf("Unexpected request: %s %s", req.Method, req.URL)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})

			ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: transport})
			wr, err := NewGitHubAPIWriter(ctx, "githubapi://org/repo?access_token=test&branch=release"+tt.target)
			if err != nil {
				t.Fatal(err)
			}
			if checked {
				t.Fatal("Unexpected branch lookup before the first write")
			}
			for range 2 {
				written = false
				_, err = wr.Write(ctx, "file.txt", strings.NewReader("content"))
				if (err != nil) != tt.wantError || written == tt.wantError {
					t.Fatalf("written=%t err=%v, want error=%t", written, err, tt.wantError)
				}
				if err != nil {
					break
				}
			}
			if checked != (tt.target != "") || created != (tt.refStatus == http.StatusNotFound) {
				t.Fatalf("checked=%t created=%t", checked, created)
			}
		})
	}
}
