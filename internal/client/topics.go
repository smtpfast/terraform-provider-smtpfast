package client

import (
	"context"
	"net/http"
	"net/url"
)

// Topic is a subscription topic: a subject contacts opt in to or out of, such
// as product updates, that broadcasts and automation emails are sent under.
type Topic struct {
	ID                  string  `json:"id"`
	Name                string  `json:"name"`
	Description         *string `json:"description"`
	DefaultSubscription string  `json:"default_subscription"`
	Visibility          string  `json:"visibility"`
	CreatedAt           string  `json:"created_at"`
	UpdatedAt           string  `json:"updated_at"`
	// SubscribedContacts is set on create only, when SubscribeExistingContacts
	// was: how many contacts were opted in.
	SubscribedContacts *int64 `json:"subscribed_contacts"`
}

// TopicCreateRequest is the body for creating a topic.
type TopicCreateRequest struct {
	Name                string  `json:"name"`
	Description         *string `json:"description,omitempty"`
	DefaultSubscription string  `json:"default_subscription"`
	Visibility          string  `json:"visibility,omitempty"`
	// SubscribeExistingContacts opts in every contact who is subscribed and
	// not suppressed now. Only with DefaultSubscription opt_out.
	SubscribeExistingContacts bool `json:"subscribe_existing_contacts,omitempty"`
}

// TopicUpdateRequest is the body for updating a topic. Name and Visibility are
// always sent, and so is Description: nil clears it. The default subscription
// cannot change.
type TopicUpdateRequest struct {
	Name        string  `json:"name"`
	Description *string `json:"description"`
	Visibility  string  `json:"visibility"`
}

// CreateTopic creates a topic.
func (c *Client) CreateTopic(ctx context.Context, req TopicCreateRequest) (*Topic, error) {
	var out Topic
	if err := c.do(ctx, http.MethodPost, "/v1/topics", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTopic fetches a topic by ID.
func (c *Client) GetTopic(ctx context.Context, id string) (*Topic, error) {
	var out Topic
	if err := c.do(ctx, http.MethodGet, "/v1/topics/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListTopics returns every topic of the team, oldest first, in one page.
func (c *Client) ListTopics(ctx context.Context) ([]Topic, error) {
	var out struct {
		Data []Topic `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/topics", nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// UpdateTopic changes a topic's name, description or visibility.
func (c *Client) UpdateTopic(ctx context.Context, id string, req TopicUpdateRequest) (*Topic, error) {
	var out Topic
	if err := c.do(ctx, http.MethodPatch, "/v1/topics/"+url.PathEscape(id), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteTopic deletes a topic and every contact's choice about it. The API
// refuses (409) while a signup form, an unsent broadcast or an active or
// paused automation uses it.
func (c *Client) DeleteTopic(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/topics/"+url.PathEscape(id), nil, nil)
}
