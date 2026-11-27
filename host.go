package shift

import "context"

// SessionReader exposes the host session history used by cross-driver handoffs.
type SessionReader interface {
	ShiftLatestSessionID(context.Context, string) (string, error)
	ShiftSession(context.Context, string) (Session, bool, error)
	ShiftSessionMessages(context.Context, string, int) ([]SessionMessage, error)
}

type Session struct {
	ProjectShiftID string
	DefaultRepoID  string
	WorkspaceID    string
	Driver         string
	ActiveEnv      string
	Prompt         string
}

type SessionMessage struct {
	Role string
	Text string
}

type ProjectSummary struct {
	ProjectShiftID string
	ProjectName    string
	BoundDirs      []string
	DefaultEnv     string
}

// BindingRequired describes a workspace that needs the user's binding choice.
type BindingRequired struct {
	RequestID        string
	WorkDir          string
	SuggestedName    string
	Reason           string
	ExistingProjects []ProjectSummary
}
