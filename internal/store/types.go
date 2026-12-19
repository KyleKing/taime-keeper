package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Status is where an issue is in its life. Blocked is not a status: it is
// derived from open blocking dependencies (see package plan), as in beads.
type Status string

// Statuses. Waiting means the work is parked on something outside the agent
// (review, CI, a human answer, a free CPU slot); its time counts as wait time.
const (
	StatusOpen       Status = "open"
	StatusInProgress Status = "in_progress"
	StatusWaiting    Status = "waiting"
	StatusDeferred   Status = "deferred"
	StatusClosed     Status = "closed"
)

// Statuses lists every valid status.
var Statuses = []Status{StatusOpen, StatusInProgress, StatusWaiting, StatusDeferred, StatusClosed}

// Type is what kind of work an issue is.
type Type string

// Types. A milestone groups goals and is never worked directly; a goal is a
// unit of deliverable work; a checkpoint is a verifiable step inside a goal; a
// follow-up is a reminder that carries no estimated work until it becomes one
// of the others.
const (
	TypeMilestone  Type = "milestone"
	TypeGoal       Type = "goal"
	TypeCheckpoint Type = "checkpoint"
	TypeBug        Type = "bug"
	TypeChore      Type = "chore"
	TypeFollowup   Type = "followup"
)

// Types lists every valid type.
var Types = []Type{TypeMilestone, TypeGoal, TypeCheckpoint, TypeBug, TypeChore, TypeFollowup}

// DepType is how one issue relates to another.
type DepType string

// Dependency types, a subset of beads'. Blocks and parent-child affect ready
// work; related and discovered-from are informational.
const (
	DepBlocks         DepType = "blocks"
	DepParentChild    DepType = "parent-child"
	DepRelated        DepType = "related"
	DepDiscoveredFrom DepType = "discovered-from"
)

// DepTypes lists every valid dependency type.
var DepTypes = []DepType{DepBlocks, DepParentChild, DepRelated, DepDiscoveredFrom}

// WaitHuman is the Issue.WaitOn value for an issue parked on a question.
const WaitHuman = "human"

// WaitReasons are the conventional values of Issue.WaitOn.
var WaitReasons = []string{"review", "ci", WaitHuman, "resource", "external"}

// ErrInvalid is wrapped by every validation failure.
var ErrInvalid = errors.New("invalid")

// ParseStatus validates a status name.
func ParseStatus(v string) (Status, error) {
	st := Status(strings.ReplaceAll(strings.ToLower(v), "-", "_"))
	if !slices.Contains(Statuses, st) {
		return "", fmt.Errorf("%w status %q (want one of %v)", ErrInvalid, v, Statuses)
	}

	return st, nil
}

// ParseType validates a type name, accepting "task" and "epic" as beads
// aliases for goal and milestone.
func ParseType(v string) (Type, error) {
	switch strings.ToLower(v) {
	case "task", "feature":
		return TypeGoal, nil
	case "epic":
		return TypeMilestone, nil
	}

	t := Type(strings.ToLower(v))
	if !slices.Contains(Types, t) {
		return "", fmt.Errorf("%w type %q (want one of %v)", ErrInvalid, v, Types)
	}

	return t, nil
}

// ParseDepType validates a dependency type name.
func ParseDepType(v string) (DepType, error) {
	d := DepType(strings.ToLower(v))
	if !slices.Contains(DepTypes, d) {
		return "", fmt.Errorf("%w dependency type %q (want one of %v)", ErrInvalid, v, DepTypes)
	}

	return d, nil
}

// Issue is one unit of planned work.
type Issue struct {
	StateSince   time.Time  `json:"state_since"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	ClosedAt     *time.Time `json:"closed_at,omitempty"`
	EstActiveMin *int       `json:"est_active_min,omitempty"`
	EstWaitMin   *int       `json:"est_wait_min,omitempty"`
	ID           string     `json:"id"`
	Project      string     `json:"project"`
	Title        string     `json:"title"`
	Description  string     `json:"description,omitempty"`
	Acceptance   string     `json:"acceptance_criteria,omitempty"`
	Notes        string     `json:"notes,omitempty"`
	Status       Status     `json:"status"`
	WaitOn       string     `json:"wait_on,omitempty"` // kept after the wait ends, so calibration knows the kind
	Due          string     `json:"due,omitempty"`     // YYYY-MM-DD, the local day the issue should be done by
	Type         Type       `json:"issue_type"`
	Assignee     string     `json:"assignee,omitempty"`
	Worktree     string     `json:"worktree,omitempty"`
	Branch       string     `json:"branch,omitempty"`
	EstBasis     string     `json:"est_basis,omitempty"`
	CreatedBy    string     `json:"created_by,omitempty"`
	CloseReason  string     `json:"close_reason,omitempty"`
	Until        string     `json:"until,omitempty"` // a deferred issue's trigger, in plan.ParseTrigger's stored form
	Repo         string     `json:"repo,omitempty"`  // normalized origin of the checkout it came from, when known
	Parent       string     `json:"parent,omitempty"`
	Handoff      *Handoff   `json:"handoff,omitempty"`
	Labels       []string   `json:"labels,omitempty"`
	Deps         []Dep      `json:"dependencies,omitempty"`
	Links        []Link     `json:"links,omitempty"`
	Comments     []Comment  `json:"comments,omitempty"`
	Priority     int        `json:"priority"`
	ActiveSec    int64      `json:"active_sec"`
	WaitSec      int64      `json:"wait_sec"`
}

// Elapsed answers the issue's accumulated active and wait seconds at now,
// including the open interval of its current state.
func (i *Issue) Elapsed(now time.Time) (int64, int64) {
	activeSec, waitSec := i.ActiveSec, i.WaitSec

	open := max(int64(now.Sub(i.StateSince).Seconds()), 0)

	switch i.Status { //nolint:exhaustive // only these two statuses accrue time
	case StatusInProgress:
		activeSec += open
	case StatusWaiting:
		waitSec += open
	}

	return activeSec, waitSec
}

// Estimated reports whether the issue has any estimate.
func (i *Issue) Estimated() bool { return i.EstActiveMin != nil || i.EstWaitMin != nil }

// Handoff is the latest note a session left on an issue for whoever claims it
// next. Links go on the issue itself.
type Handoff struct {
	At        time.Time `json:"at"`
	By        string    `json:"by"`
	State     string    `json:"state,omitempty"`
	Next      string    `json:"next,omitempty"`
	Questions []string  `json:"questions,omitempty"`
}

// Dep is a directed edge: IssueID depends on DependsOnID. For parent-child,
// IssueID is the child.
type Dep struct {
	CreatedAt   time.Time `json:"created_at"`
	IssueID     string    `json:"issue_id"`
	DependsOnID string    `json:"depends_on_id"`
	Type        DepType   `json:"type"`
	CreatedBy   string    `json:"created_by,omitempty"`
}

// Link points from an issue to something outside tk: a PR, CI run, artifact,
// commit, or doc.
type Link struct {
	CreatedAt time.Time `json:"created_at"`
	Kind      string    `json:"kind"`
	URL       string    `json:"url"`
	Title     string    `json:"title,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
}

// Comment is a free-form note on an issue.
type Comment struct {
	CreatedAt time.Time `json:"created_at"`
	Author    string    `json:"author"`
	Text      string    `json:"text"`
	ID        int64     `json:"id"`
}

// Project is a repository, keyed so every worktree and clone of it shares one
// plan, or a workspace: a folder whose checkouts, of any repository, share one.
type Project struct {
	CreatedAt time.Time `json:"created_at"`
	Key       string    `json:"key"`
	Prefix    string    `json:"prefix"`
	Workspace bool      `json:"workspace,omitempty"`
}
