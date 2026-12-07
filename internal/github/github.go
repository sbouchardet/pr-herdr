// Package github is a minimal GitHub GraphQL client that produces flat PR snapshots.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultAPI is the public GitHub GraphQL endpoint.
const DefaultAPI = "https://api.github.com/graphql"

// Review is one submitted (non-pending) PR review.
type Review struct {
	ID     string `json:"id"`
	State  string `json:"state"` // APPROVED | CHANGES_REQUESTED | COMMENTED | DISMISSED
	Author string `json:"author"`
}

// Snapshot is the PR state that diff compares between polls. JSON tags are the
// on-disk format in state.json; keep them stable.
type Snapshot struct {
	Repo           string   `json:"repo"`
	Number         int      `json:"number"`
	Title          string   `json:"title"`
	Author         string   `json:"author,omitempty"` // PR author's login; "ghost" when deleted
	URL            string   `json:"url"`
	State          string   `json:"state"` // OPEN | CLOSED | MERGED
	Draft          bool     `json:"draft"`
	ReviewDecision string   `json:"review_decision"`
	Mergeable      string   `json:"mergeable"` // MERGEABLE | CONFLICTING | UNKNOWN
	HeadSHA        string   `json:"head_sha"`
	CommentCount   int      `json:"comment_count"`
	CI             string   `json:"ci"` // SUCCESS | FAILURE | ERROR | PENDING | EXPECTED | ""
	ReviewRequests []string `json:"review_requests"`
	Reviews        []Review `json:"reviews"`
}

// Ref is the short "owner/repo#N" form.
func (s Snapshot) Ref() string { return fmt.Sprintf("%s#%d", s.Repo, s.Number) }

// errNotFound: every GraphQL error was NOT_FOUND (GitHub's answer for a missing PR/repo).
var errNotFound = errors.New("not found")

// ErrNoToken means no GitHub token could be found.
var ErrNoToken = errors.New("no GitHub token: run `gh auth login` (or set GITHUB_TOKEN)")

// Client talks to the GitHub GraphQL API.
type Client struct {
	Token string
	API   string
	HTTP  *http.Client
}

// New returns a client, or ErrNoToken when token is empty.
func New(token, api string) (*Client, error) {
	if token == "" {
		return nil, ErrNoToken
	}
	if api == "" {
		api = DefaultAPI
	}
	return &Client{Token: token, API: api, HTTP: &http.Client{Timeout: 30 * time.Second}}, nil
}

const prFields = `
  number title url state isDraft reviewDecision mergeable headRefOid
  author { login }
  repository { nameWithOwner }
  comments { totalCount }
  reviews(last: 50) { nodes { id state author { login } } }
  reviewRequests(first: 20) {
    nodes { requestedReviewer { ... on User { login } ... on Team { slug } } }
  }
  commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
`

const prQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) { pullRequest(number: $number) {` + prFields + `} } }`

const searchQuery = `query($q: String!) { search(query: $q, type: ISSUE, first: 50) {
  nodes { ... on PullRequest { number repository { nameWithOwner } } } } }`

func (c *Client) graphql(ctx context.Context, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.API, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "pr-herdr")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub unreachable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub HTTP %d: %.300s", resp.StatusCode, raw)
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("GitHub response: %w", err)
	}
	if len(envelope.Errors) > 0 {
		msgs := make([]string, len(envelope.Errors))
		notFound := true
		for i, e := range envelope.Errors {
			msgs[i] = e.Message
			notFound = notFound && e.Type == "NOT_FOUND"
		}
		if notFound {
			return errNotFound
		}
		return fmt.Errorf("GitHub GraphQL errors: %s", strings.Join(msgs, "; "))
	}
	return json.Unmarshal(envelope.Data, out)
}

// SearchPRs returns PR keys ("owner/repo#N") matching a GitHub search query.
func (c *Client) SearchPRs(ctx context.Context, q string) ([]string, error) {
	var data struct {
		Search struct {
			Nodes []struct {
				Number     int `json:"number"`
				Repository *struct {
					NameWithOwner string `json:"nameWithOwner"`
				} `json:"repository"`
			} `json:"nodes"`
		} `json:"search"`
	}
	if err := c.graphql(ctx, searchQuery, map[string]any{"q": q}, &data); err != nil {
		return nil, err
	}
	var keys []string
	for _, n := range data.Search.Nodes {
		if n.Repository != nil { // non-PR results come back as empty objects
			keys = append(keys, fmt.Sprintf("%s#%d", n.Repository.NameWithOwner, n.Number))
		}
	}
	return keys, nil
}

// FetchPR returns the PR's snapshot, or nil when the PR doesn't exist or isn't accessible.
func (c *Client) FetchPR(ctx context.Context, key string) (*Snapshot, error) {
	owner, name, number, err := SplitKey(key)
	if err != nil {
		return nil, err
	}
	var data struct {
		Repository *struct {
			PullRequest *gqlPR `json:"pullRequest"`
		} `json:"repository"`
	}
	vars := map[string]any{"owner": owner, "name": name, "number": number}
	if err := c.graphql(ctx, prQuery, vars, &data); errors.Is(err, errNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if data.Repository == nil || data.Repository.PullRequest == nil {
		return nil, nil
	}
	snap := data.Repository.PullRequest.snapshot()
	return &snap, nil
}

type gqlPR struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	State  string `json:"state"`
	Author *struct {
		Login string `json:"login"`
	} `json:"author"`
	IsDraft        bool   `json:"isDraft"`
	ReviewDecision string `json:"reviewDecision"`
	Mergeable      string `json:"mergeable"`
	HeadRefOid     string `json:"headRefOid"`
	Repository     struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
	Comments struct {
		TotalCount int `json:"totalCount"`
	} `json:"comments"`
	Reviews struct {
		Nodes []struct {
			ID     string `json:"id"`
			State  string `json:"state"`
			Author *struct {
				Login string `json:"login"`
			} `json:"author"`
		} `json:"nodes"`
	} `json:"reviews"`
	ReviewRequests struct {
		Nodes []struct {
			RequestedReviewer *struct {
				Login string `json:"login"`
				Slug  string `json:"slug"`
			} `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State string `json:"state"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

func (p gqlPR) snapshot() Snapshot {
	s := Snapshot{
		Repo:           p.Repository.NameWithOwner,
		Number:         p.Number,
		Title:          p.Title,
		URL:            p.URL,
		State:          p.State,
		Draft:          p.IsDraft,
		ReviewDecision: p.ReviewDecision,
		Mergeable:      p.Mergeable,
		HeadSHA:        p.HeadRefOid,
		CommentCount:   p.Comments.TotalCount,
		Author:         "ghost",
		ReviewRequests: []string{},
		Reviews:        []Review{},
	}
	if p.Author != nil {
		s.Author = p.Author.Login
	}
	if n := p.Commits.Nodes; len(n) > 0 && n[0].Commit.StatusCheckRollup != nil {
		s.CI = n[0].Commit.StatusCheckRollup.State
	}
	for _, n := range p.ReviewRequests.Nodes {
		if r := n.RequestedReviewer; r != nil {
			if name := r.Login + r.Slug; name != "" {
				s.ReviewRequests = append(s.ReviewRequests, name)
			}
		}
	}
	sortStrings(s.ReviewRequests)
	for _, r := range p.Reviews.Nodes {
		if r.State == "PENDING" {
			continue
		}
		author := "ghost"
		if r.Author != nil {
			author = r.Author.Login
		}
		s.Reviews = append(s.Reviews, Review{ID: r.ID, State: r.State, Author: author})
	}
	return s
}

// Viewer returns the login of the token's owner (used by doctor).
func (c *Client) Viewer(ctx context.Context) (string, error) {
	var data struct {
		Viewer struct {
			Login string `json:"login"`
		} `json:"viewer"`
	}
	if err := c.graphql(ctx, `query { viewer { login } }`, map[string]any{}, &data); err != nil {
		return "", err
	}
	return data.Viewer.Login, nil
}
