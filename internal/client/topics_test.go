package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func TestCreateTopicOmitsUnsetFields(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/topics" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["name"] != "Product updates" || body["default_subscription"] != "opt_in" || body["visibility"] != "public" {
			t.Errorf("unexpected body: %v", body)
		}
		for _, k := range []string{"description", "subscribe_existing_contacts"} {
			if _, ok := body[k]; ok {
				t.Errorf("%s sent although unset: %v", k, body)
			}
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"object":"topic","id":"top_1","name":"Product updates","description":null,"default_subscription":"opt_in","visibility":"public","created_at":"2026-10-01T10:00:00.000Z","updated_at":"2026-10-01T10:00:00.000Z"}`))
	})

	got, err := c.CreateTopic(context.Background(), TopicCreateRequest{Name: "Product updates", DefaultSubscription: "opt_in", Visibility: "public"})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}
	if got.ID != "top_1" || got.Description != nil || got.Visibility != "public" || got.SubscribedContacts != nil {
		t.Fatalf("unexpected topic: %+v", got)
	}
}

func TestCreateTopicSubscribesExistingContacts(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["subscribe_existing_contacts"] != true {
			t.Errorf("subscribe_existing_contacts = %v, want true", body["subscribe_existing_contacts"])
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"object":"topic","id":"top_1","name":"News","description":null,"default_subscription":"opt_out","visibility":"private","created_at":"2026-10-01T10:00:00.000Z","updated_at":"2026-10-01T10:00:00.000Z","subscribed_contacts":1200}`))
	})

	got, err := c.CreateTopic(context.Background(), TopicCreateRequest{Name: "News", DefaultSubscription: "opt_out", SubscribeExistingContacts: true})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}
	if got.SubscribedContacts == nil || *got.SubscribedContacts != 1200 {
		t.Fatalf("subscribed_contacts = %v, want 1200", got.SubscribedContacts)
	}
}

// The description is always sent on update, so nil clears it.
func TestUpdateTopicSendsNullDescription(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/v1/topics/top_1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if v, ok := body["description"]; !ok || v != nil {
			t.Errorf("description = %v (sent: %v), want null", v, ok)
		}
		if _, ok := body["default_subscription"]; ok {
			t.Errorf("default_subscription sent on update: %v", body)
		}
		_, _ = w.Write([]byte(`{"object":"topic","id":"top_1","name":"News","description":null,"default_subscription":"opt_out","visibility":"private","created_at":"2026-10-01T10:00:00.000Z","updated_at":"2026-10-01T11:00:00.000Z"}`))
	})

	got, err := c.UpdateTopic(context.Background(), "top_1", TopicUpdateRequest{Name: "News", Visibility: "private"})
	if err != nil {
		t.Fatalf("UpdateTopic: %v", err)
	}
	if got.Name != "News" || got.Description != nil {
		t.Fatalf("unexpected topic: %+v", got)
	}
}

func TestListTopics(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/topics" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"object":"list","has_more":false,"data":[{"id":"top_1","name":"News","description":"Monthly","default_subscription":"opt_out","visibility":"public","created_at":"2026-10-01T10:00:00.000Z","updated_at":"2026-10-01T10:00:00.000Z"}],"total":1,"topic_limit":50,"subscribed_contacts":3}`))
	})

	got, err := c.ListTopics(context.Background())
	if err != nil {
		t.Fatalf("ListTopics: %v", err)
	}
	if len(got) != 1 || got[0].ID != "top_1" || got[0].Description == nil || *got[0].Description != "Monthly" {
		t.Fatalf("unexpected topics: %+v", got)
	}
}

func TestDeleteTopicInUse(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/topics/top_1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"A signup form uses this topic"}`))
	})

	err := c.DeleteTopic(context.Background(), "top_1")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict || apiErr.Message != "A signup form uses this topic" {
		t.Fatalf("DeleteTopic error = %v", err)
	}
}
