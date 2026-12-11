package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// PlanStatus is where a plan is in its life.
type PlanStatus string

const (
	PlanDrafting PlanStatus = "drafting" // Core is reading the ticket and the code
	PlanProposed PlanStatus = "proposed" // waiting for the user's approval
	PlanApproved PlanStatus = "approved" // tasks start as their dependencies finish
	PlanDone     PlanStatus = "done"
	PlanFailed   PlanStatus = "failed"
	PlanRejected PlanStatus = "rejected" // only when the user gives up on it
)

// TaskStatus is one task's progress.
type TaskStatus string

const (
	TaskPending TaskStatus = "pending"
	TaskRunning TaskStatus = "running"
	TaskDone    TaskStatus = "done"
	TaskFailed  TaskStatus = "failed"
	// TaskCancelled: you stopped or deleted its agent. Unlike a failure it
	// raises no alarm; a plan left with nothing to run is cancelled.
	TaskCancelled TaskStatus = "cancelled"
)

// PlanTask is one unit of work for one crew member.
type PlanTask struct {
	ID        string     `json:"id"`
	Role      Role       `json:"role"`
	Title     string     `json:"title"`
	Prompt    string     `json:"prompt"`
	DependsOn []string   `json:"dependsOn,omitempty"`
	Status    TaskStatus `json:"status"`
	Session   SessionID  `json:"session,omitempty"`
	Note      string     `json:"note,omitempty"` // why it failed, if it did
}

// Plan is Core's proposal for one mission, approved by the user before any
// agent starts.
type Plan struct {
	Key      string `json:"key"` // Jira key or P-xxxxxx
	RepoPath string `json:"repoPath"`
	Ticket   string `json:"ticket"` // the task text Core planned from
	Summary  string `json:"summary"`
	// Changes: what the code will do differently once the plan is done, in a
	// few short lines (what you approve, rather than the steps).
	Changes []string `json:"changes,omitempty"`
	// Target is the branch the plan\'s work merges into, when not the default.
	Target      string     `json:"target,omitempty"`
	Tasks       []PlanTask `json:"tasks"`
	Status      PlanStatus `json:"status"`
	Core        SessionID  `json:"core,omitempty"`
	Skip        []Role     `json:"skip,omitempty"`     // roles the user chose to leave out (qa, review)
	Feedback    string     `json:"feedback,omitempty"` // last rejection reason
	Revisions   int        `json:"revisions"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	ProposedAt  *time.Time `json:"proposedAt,omitempty"`
	ApprovedAt  *time.Time `json:"approvedAt,omitempty"`
	CompletedAt *time.Time `json:"completedAt,omitempty"`
}

// Task returns the task with id, or nil.
func (p *Plan) Task(id string) *PlanTask {
	for i := range p.Tasks {
		if p.Tasks[i].ID == id {
			return &p.Tasks[i]
		}
	}
	return nil
}

// MaxPlanTasks bounds how much one plan can start.
const MaxPlanTasks = 8

var taskID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// ValidateTasks checks a submitted task list: ids, roles, dependencies, no
// cycles, and that every QA or Review task follows a Dev task whose branch it
// will check.
func ValidateTasks(tasks []PlanTask) error {
	if len(tasks) == 0 {
		return fmt.Errorf("the plan has no tasks")
	}
	if len(tasks) > MaxPlanTasks {
		return fmt.Errorf("the plan has %d tasks; at most %d", len(tasks), MaxPlanTasks)
	}
	byID := map[string]*PlanTask{}
	for i := range tasks {
		t := &tasks[i]
		if !taskID.MatchString(t.ID) {
			return fmt.Errorf("task id %q: use lowercase letters, digits and dashes, like t1", t.ID)
		}
		if byID[t.ID] != nil {
			return fmt.Errorf("task id %q is used twice", t.ID)
		}
		byID[t.ID] = t
		switch t.Role {
		case RoleDev, RoleQA, RoleReview:
		default:
			return fmt.Errorf("task %s: role must be dev, qa or review", t.ID)
		}
		if strings.TrimSpace(t.Title) == "" || strings.TrimSpace(t.Prompt) == "" {
			return fmt.Errorf("task %s needs a title and a prompt", t.ID)
		}
	}
	for _, t := range tasks {
		for _, d := range t.DependsOn {
			if d == t.ID {
				return fmt.Errorf("task %s depends on itself", t.ID)
			}
			if byID[d] == nil {
				return fmt.Errorf("task %s depends on unknown task %s", t.ID, d)
			}
		}
		if t.Role != RoleDev && DevDependency(tasks, t) == "" {
			return fmt.Errorf("task %s (%s) must depend on a dev task, whose branch it will check", t.ID, t.Role.Label())
		}
	}
	// cycle check (depth-first)
	state := map[string]int{}
	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case 1:
			return fmt.Errorf("tasks depend on each other in a loop at %s", id)
		case 2:
			return nil
		}
		state[id] = 1
		for _, d := range byID[id].DependsOn {
			if err := visit(d); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	for _, t := range tasks {
		if err := visit(t.ID); err != nil {
			return err
		}
	}
	return nil
}

// DevDependency returns the first dev task t depends on, directly, or "".
func DevDependency(tasks []PlanTask, t PlanTask) string {
	for _, d := range t.DependsOn {
		for _, o := range tasks {
			if o.ID == d && o.Role == RoleDev {
				return d
			}
		}
	}
	return ""
}

// Skips reports whether the plan leaves out role.
func (p Plan) Skips(role Role) bool {
	for _, r := range p.Skip {
		if r == role {
			return true
		}
	}
	return false
}

// DropRole removes every task with role and removes them from other tasks'
// dependencies. Only QA and Review can be dropped: nothing builds on them.
func DropRole(tasks []PlanTask, role Role) ([]PlanTask, int) {
	gone := map[string]bool{}
	var kept []PlanTask
	for _, t := range tasks {
		if t.Role == role {
			gone[t.ID] = true
			continue
		}
		kept = append(kept, t)
	}
	for i := range kept {
		var deps []string
		for _, d := range kept[i].DependsOn {
			if !gone[d] {
				deps = append(deps, d)
			}
		}
		kept[i].DependsOn = deps
	}
	return kept, len(gone)
}
