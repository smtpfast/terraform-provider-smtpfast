package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// Error codes the automations API answers with.
const (
	// AutomationNotDeletableCode: only a draft that never ran, or an archived
	// automation, can be deleted.
	AutomationNotDeletableCode = "not_deletable"
	// AutomationArchivedCode: an archived automation is read-only.
	AutomationArchivedCode = "archived"
)

// AutomationStep is one step of an automation. Config depends on Type and is
// kept as raw JSON.
type AutomationStep struct {
	Key    string          `json:"key"`
	Type   string          `json:"type"`
	Config json.RawMessage `json:"config"`
}

// AutomationConnection links two steps by key.
type AutomationConnection struct {
	From string `json:"from"`
	To   string `json:"to"`
	Type string `json:"type,omitempty"`
}

// AutomationDefinition is what an automation does: its steps, the connections
// between them, and its settings (raw JSON).
type AutomationDefinition struct {
	Steps       []AutomationStep       `json:"steps"`
	Connections []AutomationConnection `json:"connections"`
	Settings    json.RawMessage        `json:"settings"`
}

// AutomationVersion is the published version that new runs use.
type AutomationVersion struct {
	ID        string `json:"id"`
	Version   int64  `json:"version"`
	CreatedAt string `json:"created_at"`
}

// Automation is an automation as the API returns it. The definition fields
// are the draft; Published is the version that runs.
type Automation struct {
	ID                    string             `json:"id"`
	Name                  string             `json:"name"`
	Description           *string            `json:"description"`
	Status                string             `json:"status"`
	PausedReason          *string            `json:"paused_reason"`
	PausedDetail          *string            `json:"paused_detail"`
	HasUnpublishedChanges bool               `json:"has_unpublished_changes"`
	ActivatedAt           *string            `json:"activated_at"`
	ArchivedAt            *string            `json:"archived_at"`
	CreatedAt             string             `json:"created_at"`
	UpdatedAt             string             `json:"updated_at"`
	Published             *AutomationVersion `json:"published"`
	AutomationDefinition
}

// AutomationFields is what Terraform writes: the name, the description (nil
// clears it on update) and, when set, the whole draft definition.
type AutomationFields struct {
	Name        string
	Description *string
	Definition  *AutomationDefinition
}

func (f AutomationFields) body(update bool) map[string]any {
	b := map[string]any{"name": f.Name}
	switch {
	case f.Description != nil:
		b["description"] = *f.Description
	case update:
		b["description"] = nil
	}
	if d := f.Definition; d != nil {
		// Steps and connections always go together, and settings with them,
		// so the draft is exactly the definition sent.
		steps := d.Steps
		if steps == nil {
			steps = []AutomationStep{}
		}
		connections := d.Connections
		if connections == nil {
			connections = []AutomationConnection{}
		}
		settings := d.Settings
		if len(settings) == 0 {
			settings = json.RawMessage(`{}`)
		}
		b["steps"] = steps
		b["connections"] = connections
		b["settings"] = settings
	}
	return b
}

// CreateAutomation creates an automation as a draft.
func (c *Client) CreateAutomation(ctx context.Context, fields AutomationFields) (*Automation, error) {
	var out Automation
	if err := c.do(ctx, http.MethodPost, "/v1/automations", fields.body(false), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetAutomation fetches an automation: its draft, its published version and
// its status.
func (c *Client) GetAutomation(ctx context.Context, id string) (*Automation, error) {
	var out Automation
	if err := c.do(ctx, http.MethodGet, "/v1/automations/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateAutomation changes the name and description and, when
// fields.Definition is set, replaces the draft. A live automation keeps
// running its published version until the draft is published.
func (c *Client) UpdateAutomation(ctx context.Context, id string, fields AutomationFields) (*Automation, error) {
	var out Automation
	if err := c.do(ctx, http.MethodPatch, "/v1/automations/"+url.PathEscape(id), fields.body(true), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CheckAutomations lists one automation, to tell whether the team has
// automations at all: teams without them get 404 from every automation call.
func (c *Client) CheckAutomations(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/v1/automations?limit=1", nil, nil)
}

func (c *Client) automationAction(ctx context.Context, id, action string) (*Automation, error) {
	var out Automation
	if err := c.do(ctx, http.MethodPost, "/v1/automations/"+url.PathEscape(id)+"/"+action, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PublishAutomation checks the draft in full and saves it as the version new
// runs use. With no unpublished changes it changes nothing.
func (c *Client) PublishAutomation(ctx context.Context, id string) (*Automation, error) {
	return c.automationAction(ctx, id, "publish")
}

// ActivateAutomation starts a published automation, or resumes a paused one.
func (c *Client) ActivateAutomation(ctx context.Context, id string) (*Automation, error) {
	return c.automationAction(ctx, id, "activate")
}

// PauseAutomation stops an active automation. Runs stay where they are.
func (c *Client) PauseAutomation(ctx context.Context, id string) (*Automation, error) {
	return c.automationAction(ctx, id, "pause")
}

// ArchiveAutomation ends a paused automation (or a draft) for good: live runs
// exit and the automation becomes read-only.
func (c *Client) ArchiveAutomation(ctx context.Context, id string) (*Automation, error) {
	return c.automationAction(ctx, id, "archive")
}

// DeleteAutomation deletes a draft that never ran, or an archived automation,
// with its runs. Any other automation answers 409 not_deletable.
func (c *Client) DeleteAutomation(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/automations/"+url.PathEscape(id), nil, nil)
}
