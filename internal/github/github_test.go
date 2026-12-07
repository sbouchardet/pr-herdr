package github

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestParsePR(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/acme/app/pull/7/files": "acme/app#7",
		"  acme/app#07 ": "acme/app#7",
	} {
		if got, err := ParsePR(in); err != nil || got != want {
			t.Errorf("ParsePR(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParsePR("acme/app"); err == nil {
		t.Error("expected error")
	}
}

const prResponse = `{"data":{"repository":{"pullRequest":{
  "number":7,"title":"Add thing","url":"https://github.com/acme/app/pull/7","state":"OPEN",
  "isDraft":false,"reviewDecision":null,"mergeable":"MERGEABLE","headRefOid":"abc",
  "author":{"login":"alice"},"repository":{"nameWithOwner":"acme/app"},"comments":{"totalCount":3},
  "reviews":{"nodes":[
    {"id":"r1","state":"APPROVED","author":{"login":"eve"}},
    {"id":"r2","state":"PENDING","author":{"login":"me"}},
    {"id":"r3","state":"COMMENTED","author":null}]},
  "reviewRequests":{"nodes":[{"requestedReviewer":{"slug":"team-z"}},{"requestedReviewer":{"login":"bob"}}]},
  "commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]}
}}}}`

func TestFetchPR(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("missing auth header")
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"number":7`) {
			t.Errorf("variables not sent: %s", body)
		}
		_, _ = w.Write([]byte(prResponse))
	}))
	defer srv.Close()
	c, _ := New("tok", srv.URL)
	s, err := c.FetchPR(context.Background(), "acme/app#7")
	if err != nil {
		t.Fatal(err)
	}
	if s.CI != "FAILURE" || s.CommentCount != 3 || s.ReviewDecision != "" || s.HeadSHA != "abc" || s.Author != "alice" {
		t.Errorf("bad snapshot %+v", s)
	}
	if !slices.Equal(s.ReviewRequests, []string{"bob", "team-z"}) {
		t.Errorf("review requests %v", s.ReviewRequests)
	}
	if len(s.Reviews) != 2 || s.Reviews[1].Author != "ghost" {
		t.Errorf("reviews %+v (pending must be dropped, null author → ghost)", s.Reviews)
	}
}

func TestGraphQLErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errors":[{"message":"Bad credentials"}]}`))
	}))
	defer srv.Close()
	c, _ := New("tok", srv.URL)
	if _, err := c.SearchPRs(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "Bad credentials") {
		t.Fatalf("got %v", err)
	}
}

func TestNoToken(t *testing.T) {
	if _, err := New("", ""); err != ErrNoToken {
		t.Fatalf("got %v", err)
	}
}

func TestFetchPRNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"repository":{"pullRequest":null}},"errors":[{"type":"NOT_FOUND","message":"Could not resolve"}]}`))
	}))
	defer srv.Close()
	c, _ := New("tok", srv.URL)
	if s, err := c.FetchPR(context.Background(), "acme/app#999"); s != nil || err != nil {
		t.Fatalf("got %v, %v; want nil, nil", s, err)
	}
}
