package herdr

import (
	"context"

	"github.com/sbouchardet/pr-herdr/internal/tracking"
)

// Panes is the tracking core's Panes port over a Client: every call goes to
// the given session ("" = the client's own).
type Panes struct{ Client Client }

// OpenTab implements tracking.Panes.
func (p Panes) OpenTab(ctx context.Context, session, workspace, label, cwd string) (string, error) {
	return p.Client.In(session).OpenTab(ctx, workspace, label, cwd)
}

// ReportMetadata implements tracking.Panes.
func (p Panes) ReportMetadata(ctx context.Context, session, paneID, title string, tokens map[string]string) error {
	return p.Client.In(session).ReportMetadata(ctx, paneID, title, tokens)
}

// DescribePane implements tracking.Panes.
func (p Panes) DescribePane(ctx context.Context, session, paneID string) (tracking.PaneInfo, error) {
	info, err := p.Client.In(session).DescribePane(ctx, paneID)
	return tracking.PaneInfo{Workspace: info.Workspace, Agent: info.Agent}, err
}

// StartAgent implements tracking.Panes.
func (p Panes) StartAgent(ctx context.Context, session, paneID, name, kind string) error {
	return p.Client.In(session).StartAgent(ctx, paneID, name, kind)
}

// PromptAgent implements tracking.Panes.
func (p Panes) PromptAgent(ctx context.Context, session, paneID, text string) error {
	return p.Client.In(session).PromptAgent(ctx, paneID, text)
}
