// Package gh reads pull requests through the gh CLI (shelled out through the
// runner seam) and keeps every command it ran as evidence.
package gh

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
)

// Client runs gh for one repository.
type Client struct {
	R    runner.Runner
	Repo string // owner/name; empty = the current directory's repo
	Dir  string

	mu    sync.Mutex
	log   []runner.Summary
	files map[int][]string
	req   map[int][]Required
}

// Log returns the commands run so far, as evidence.
func (c *Client) Log() []runner.Summary {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]runner.Summary(nil), c.log...)
}

// TakeLog returns and clears the log (one gate's evidence at a time).
func (c *Client) TakeLog() []runner.Summary {
	c.mu.Lock()
	defer c.mu.Unlock()
	l := c.log
	c.log = nil
	return l
}

// Run runs gh with args and records it.
func (c *Client) Run(ctx context.Context, args ...string) (runner.Result, error) {
	cmd := runner.Cmd{Name: "gh", Args: args, Dir: c.Dir}
	res, err := c.R.Run(ctx, cmd)
	c.mu.Lock()
	c.log = append(c.log, runner.Summarize(cmd, res, 3))
	c.mu.Unlock()
	if err != nil {
		return res, err
	}
	if res.Exit != 0 {
		return res, fmt.Errorf("%s: exit %d: %s", cmd.String(), res.Exit, strings.TrimSpace(firstNonEmpty(res.Stderr, res.Stdout)))
	}
	return res, nil
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// RepoName returns owner/name, asking gh when Repo is empty.
func (c *Client) RepoName(ctx context.Context) (string, error) {
	if c.Repo != "" {
		return c.Repo, nil
	}
	res, err := c.Run(ctx, "repo", "view", "--json", "nameWithOwner", "--jq", ".nameWithOwner")
	if err != nil {
		return "", err
	}
	c.Repo = strings.TrimSpace(res.Stdout)
	return c.Repo, nil
}

// Check is one entry of statusCheckRollup: a CheckRun or a StatusContext.
type Check struct {
	Typename     string `json:"__typename"`
	Name         string `json:"name"`
	Context      string `json:"context"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	State        string `json:"state"`
	StartedAt    Time   `json:"startedAt"`
	CompletedAt  Time   `json:"completedAt"`
	WorkflowName string `json:"workflowName"`
	DetailsURL   string `json:"detailsUrl"`
	TargetURL    string `json:"targetUrl"`
}

// Time is a timestamp gh may print as "", null or RFC 3339 (a check that has
// not started or finished has an empty one).
type Time struct{ time.Time }

// UnmarshalJSON accepts "", null and RFC 3339.
func (t *Time) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		t.Time = time.Time{}
		return nil
	}
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return err
	}
	t.Time = v
	return nil
}

// MarshalJSON writes RFC 3339, or "" for the zero time.
func (t Time) MarshalJSON() ([]byte, error) {
	if t.IsZero() {
		return []byte(`""`), nil
	}
	return []byte(`"` + t.Format(time.RFC3339Nano) + `"`), nil
}

// Label returns the check's display name.
func (k Check) Label() string {
	if k.Name != "" {
		return k.Name
	}
	return k.Context
}

// When returns the newest timestamp on the check.
func (k Check) When() time.Time {
	if k.CompletedAt.After(k.StartedAt.Time) {
		return k.CompletedAt.Time
	}
	return k.StartedAt.Time
}

// Outcome classifies a check: pass, fail or pending.
func (k Check) Outcome() string {
	if k.Typename == "StatusContext" || (k.Status == "" && k.State != "") {
		switch strings.ToUpper(k.State) {
		case "SUCCESS":
			return "pass"
		case "PENDING", "EXPECTED", "":
			return "pending"
		default:
			return "fail"
		}
	}
	if strings.ToUpper(k.Status) != "COMPLETED" {
		return "pending"
	}
	switch strings.ToUpper(k.Conclusion) {
	case "SUCCESS", "NEUTRAL", "SKIPPED":
		return "pass"
	default:
		return "fail"
	}
}

// Login is a GitHub user reference.
type Login struct {
	Login string `json:"login"`
}

// Review is one submitted review.
type Review struct {
	Author      Login     `json:"author"`
	State       string    `json:"state"`
	SubmittedAt time.Time `json:"submittedAt"`
}

// PR is the subset of `gh pr view --json` gship reads.
type PR struct {
	Number            int                     `json:"number"`
	URL               string                  `json:"url"`
	State             string                  `json:"state"`
	IsDraft           bool                    `json:"isDraft"`
	Body              string                  `json:"body"`
	HeadRefOid        string                  `json:"headRefOid"`
	HeadRefName       string                  `json:"headRefName"`
	BaseRefName       string                  `json:"baseRefName"`
	MergeStateStatus  string                  `json:"mergeStateStatus"`
	ReviewDecision    string                  `json:"reviewDecision"`
	Author            Login                   `json:"author"`
	MergeCommit       *struct{ Oid string }   `json:"mergeCommit"`
	Labels            []struct{ Name string } `json:"labels"`
	LatestReviews     []Review                `json:"latestReviews"`
	Reviews           []Review                `json:"reviews"`
	ReviewRequests    []json.RawMessage       `json:"reviewRequests"`
	StatusCheckRollup []Check                 `json:"statusCheckRollup"`
}

// MergeOid returns the merge commit, or "".
func (p PR) MergeOid() string {
	if p.MergeCommit == nil {
		return ""
	}
	return p.MergeCommit.Oid
}

// HasLabel reports whether the PR carries a label.
func (p PR) HasLabel(name string) bool {
	for _, l := range p.Labels {
		if strings.EqualFold(l.Name, name) {
			return true
		}
	}
	return false
}

// View fetches the named fields of a PR.
func (c *Client) View(ctx context.Context, pr int, fields ...string) (PR, error) {
	repo, err := c.RepoName(ctx)
	if err != nil {
		return PR{}, err
	}
	res, err := c.Run(ctx, "pr", "view", strconv.Itoa(pr), "--repo", repo, "--json", strings.Join(fields, ","))
	if err != nil {
		return PR{}, err
	}
	var p PR
	if err := json.Unmarshal([]byte(res.Stdout), &p); err != nil {
		return PR{}, fmt.Errorf("gh pr view: %w", err)
	}
	c.digest(p)
	return p, nil
}

// Files lists every changed path (paginated; gh pr view stops at 100).
func (c *Client) Files(ctx context.Context, pr int) ([]string, error) {
	c.mu.Lock()
	if f, ok := c.files[pr]; ok {
		c.mu.Unlock()
		return f, nil
	}
	c.mu.Unlock()
	repo, err := c.RepoName(ctx)
	if err != nil {
		return nil, err
	}
	res, err := c.Run(ctx, "api", fmt.Sprintf("repos/%s/pulls/%d/files", repo, pr), "--paginate", "--jq", ".[].filename")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(res.Stdout, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	c.mu.Lock()
	if c.files == nil {
		c.files = map[int][]string{}
	}
	c.files[pr] = out
	c.mu.Unlock()
	return out, nil
}

// Diff returns the PR's unified diff.
func (c *Client) Diff(ctx context.Context, pr int) (string, error) {
	repo, err := c.RepoName(ctx)
	if err != nil {
		return "", err
	}
	res, err := c.Run(ctx, "pr", "diff", strconv.Itoa(pr), "--repo", repo)
	return res.Stdout, err
}

// Thread is one review thread.
type Thread struct {
	IsResolved bool   `json:"isResolved"`
	IsOutdated bool   `json:"isOutdated"`
	Path       string `json:"path"`
	Author     string `json:"author"`
	First      string `json:"first"`
}

// ThreadsQuery is the GraphQL query for review threads.
const ThreadsQuery = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){pullRequest(number:$number){reviewThreads(first:100){nodes{isResolved isOutdated path comments(first:1){nodes{author{login} body}}}}}}}`

// Threads lists the PR's review threads.
func (c *Client) Threads(ctx context.Context, pr int) ([]Thread, error) {
	repo, err := c.RepoName(ctx)
	if err != nil {
		return nil, err
	}
	owner, name, _ := strings.Cut(repo, "/")
	res, err := c.Run(ctx, "api", "graphql", "-f", "query="+ThreadsQuery, "-f", "owner="+owner, "-f", "name="+name, "-F", fmt.Sprintf("number=%d", pr))
	if err != nil {
		return nil, err
	}
	var raw struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					ReviewThreads struct {
						Nodes []struct {
							IsResolved bool   `json:"isResolved"`
							IsOutdated bool   `json:"isOutdated"`
							Path       string `json:"path"`
							Comments   struct {
								Nodes []struct {
									Author Login  `json:"author"`
									Body   string `json:"body"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(res.Stdout), &raw); err != nil {
		return nil, fmt.Errorf("review threads: %w", err)
	}
	var out []Thread
	for _, n := range raw.Data.Repository.PullRequest.ReviewThreads.Nodes {
		t := Thread{IsResolved: n.IsResolved, IsOutdated: n.IsOutdated, Path: n.Path}
		if len(n.Comments.Nodes) > 0 {
			t.Author = n.Comments.Nodes[0].Author.Login
			t.First = runner.Head(n.Comments.Nodes[0].Body, 1)
		}
		out = append(out, t)
	}
	return out, nil
}

// User returns the authenticated login.
func (c *Client) User(ctx context.Context) (string, error) {
	res, err := c.Run(ctx, "api", "user", "--jq", ".login")
	return strings.TrimSpace(res.Stdout), err
}

// Permission returns admin|maintain|write|triage|read|none for a user.
func (c *Client) Permission(ctx context.Context, user string) (string, error) {
	repo, err := c.RepoName(ctx)
	if err != nil {
		return "", err
	}
	res, err := c.Run(ctx, "api", fmt.Sprintf("repos/%s/collaborators/%s/permission", repo, user), "--jq", ".role_name // .permission")
	return strings.TrimSpace(res.Stdout), err
}

// TeamMembers lists the logins in org/team.
func (c *Client) TeamMembers(ctx context.Context, org, team string) ([]string, error) {
	res, err := c.Run(ctx, "api", fmt.Sprintf("orgs/%s/teams/%s/members", org, team), "--paginate", "--jq", ".[].login")
	if err != nil {
		return nil, err
	}
	return strings.Fields(res.Stdout), nil
}

// digest replaces the last log entry's raw JSON with the fields gship read,
// so the evidence is short and carries no profile details.
func (c *Client) digest(p PR) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.log) == 0 {
		return
	}
	var labels []string
	for _, l := range p.Labels {
		labels = append(labels, l.Name)
	}
	parts := []string{}
	add := func(k, v string) {
		if v != "" {
			parts = append(parts, k+"="+v)
		}
	}
	add("state", p.State)
	add("draft", map[bool]string{true: "true"}[p.IsDraft])
	add("head", short(p.HeadRefOid))
	add("merge", short(p.MergeOid()))
	add("mergeStateStatus", p.MergeStateStatus)
	add("reviewDecision", p.ReviewDecision)
	if p.StatusCheckRollup != nil {
		add("checks", strconv.Itoa(len(p.StatusCheckRollup)))
	}
	if p.LatestReviews != nil {
		add("reviews", strconv.Itoa(len(p.LatestReviews)))
	}
	add("labels", strings.Join(labels, ","))
	c.log[len(c.log)-1].Summary = strings.Join(parts, " ")
}

func short(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

// Required is one required check as `gh pr checks --required` reports it.
type Required struct {
	Name   string `json:"name"`
	Bucket string `json:"bucket"` // pass | fail | pending | skipping | cancel
}

// RequiredChecks lists the PR's required checks. ok is false when gh could
// not tell (no branch protection, or an error): then every check counts.
func (c *Client) RequiredChecks(ctx context.Context, pr int) ([]Required, bool) {
	c.mu.Lock()
	if r, ok := c.req[pr]; ok {
		c.mu.Unlock()
		return r, len(r) > 0
	}
	c.mu.Unlock()
	out, ok := c.requiredChecks(ctx, pr)
	c.mu.Lock()
	if c.req == nil {
		c.req = map[int][]Required{}
	}
	c.req[pr] = out
	c.mu.Unlock()
	return out, ok
}

func (c *Client) requiredChecks(ctx context.Context, pr int) ([]Required, bool) {
	repo, err := c.RepoName(ctx)
	if err != nil {
		return nil, false
	}
	// gh pr checks exits 1 when a check failed and 8 when one is pending,
	// and still prints the JSON: read it, so a pending or red required
	// check is judged as such instead of dropping to "every check counts".
	cmd := runner.Cmd{Name: "gh", Args: []string{"pr", "checks", strconv.Itoa(pr), "--repo", repo, "--required", "--json", "name,bucket"}, Dir: c.Dir}
	res, err := c.R.Run(ctx, cmd)
	c.mu.Lock()
	c.log = append(c.log, runner.Summarize(cmd, res, 3))
	c.mu.Unlock()
	if err != nil || (res.Exit != 0 && res.Exit != 1 && res.Exit != 8) {
		return nil, false
	}
	var out []Required
	if json.Unmarshal([]byte(res.Stdout), &out) != nil || len(out) == 0 {
		return nil, false
	}
	return out, true
}
