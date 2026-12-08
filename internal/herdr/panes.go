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

// SetTitle implements tracking.Panes.
func (p Panes) SetTitle(ctx context.Context, session, paneID, title string) error {
	return p.Client.In(session).SetPaneTitle(ctx, paneID, title)
}

// DescribePane implements tracking.Panes.
func (p Panes) DescribePane(ctx context.Context, session, paneID string) (tracking.PaneInfo, error) {
	info, err := p.Client.In(session).DescribePane(ctx, paneID)
	return tracking.PaneInfo{Workspace: info.Workspace, Agent: info.Agent, TabPanes: info.TabPanes}, err
}

// LabelPane implements tracking.Panes.
func (p Panes) LabelPane(ctx context.Context, session, paneID, label string) error {
	return p.Client.In(session).LabelPane(ctx, paneID, label)
}

// LabelTab implements tracking.Panes.
func (p Panes) LabelTab(ctx context.Context, session, paneID, label string) error {
	return p.Client.In(session).LabelTab(ctx, paneID, label)
}

// StartAgent implements tracking.Panes.
func (p Panes) StartAgent(ctx context.Context, session, paneID, name, kind string) error {
	return p.Client.In(session).StartAgent(ctx, paneID, name, kind)
}

// PromptAgent implements tracking.Panes.
func (p Panes) PromptAgent(ctx context.Context, session, paneID, text string) error {
	return p.Client.In(session).PromptAgent(ctx, paneID, text)
}
