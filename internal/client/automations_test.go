package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

const automationJSON = `{"object":"automation","id":"aut_1","name":"Welcome","description":null,"status":"draft","paused_reason":null,"paused_detail":null,"paused_at":null,"has_unpublished_changes":true,"trigger":{"type":"manual","ref":null},"activated_at":null,"archived_at":null,"created_at":"2026-10-01T10:00:00.000Z","updated_at":"2026-10-01T10:00:00.000Z","steps":[{"key":"trigger","type":"trigger","config":{"type":"manual"}},{"key":"wait","type":"delay","config":{"duration":"2 days"}}],"connections":[{"from":"trigger","to":"wait","type":"default"}],"settings":{"reentry":"once","goal":null,"exit_on_enter":null,"send_window":null},"published":null}`

func TestCreateAutomationSendsTheDefinition(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/automations" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["name"] != "Welcome" {
			t.Errorf("name = %v", body["name"])
		}
		if _, ok := body["description"]; ok {
			t.Errorf("description sent although unset on create: %v", body)
		}
		steps, _ := body["steps"].([]any)
		if len(steps) != 2 {
			t.Fatalf("steps = %v", body["steps"])
		}
		cfg, _ := steps[1].(map[string]any)["config"].(map[string]any)
		if cfg["duration"] != "2 days" {
			t.Errorf("step config = %v", cfg)
		}
		// Unset settings go as {}, which the API reads as its defaults.
		if settings, ok := body["settings"].(map[string]any); !ok || len(settings) != 0 {
			t.Errorf("settings = %v, want {}", body["settings"])
		}
		if conns, ok := body["connections"].([]any); !ok || len(conns) != 1 {
			t.Errorf("connections = %v", body["connections"])
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(automationJSON))
	})

	got, err := c.CreateAutomation(context.Background(), AutomationFields{
		Name: "Welcome",
		Definition: &AutomationDefinition{
			Steps: []AutomationStep{
				{Key: "trigger", Type: "trigger", Config: json.RawMessage(`{"type":"manual"}`)},
				{Key: "wait", Type: "delay", Config: json.RawMessage(`{"duration":"2 days"}`)},
			},
			Connections: []AutomationConnection{{From: "trigger", To: "wait"}},
		},
	})
	if err != nil {
		t.Fatalf("CreateAutomation: %v", err)
	}
	if got.ID != "aut_1" || got.Status != "draft" || !got.HasUnpublishedChanges || got.Published != nil {
		t.Fatalf("unexpected automation: %+v", got)
	}
	if len(got.Steps) != 2 || string(got.Steps[1].Config) != `{"duration":"2 days"}` || got.Connections[0].Type != "default" {
		t.Fatalf("unexpected definition: %+v", got.AutomationDefinition)
	}
	if string(got.Settings) != `{"reentry":"once","goal":null,"exit_on_enter":null,"send_window":null}` {
		t.Fatalf("settings = %s", got.Settings)
	}
}

// A rename alone leaves the draft (and so what is published) alone, and the
// description is sent as null to clear it.
func TestUpdateAutomationWithoutDefinition(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/v1/automations/aut_1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, k := range []string{"steps", "connections", "settings"} {
			if _, ok := body[k]; ok {
				t.Errorf("%s sent on a rename: %v", k, body)
			}
		}
		if v, ok := body["description"]; !ok || v != nil {
			t.Errorf("description = %v (sent: %v), want null", v, ok)
		}
		_, _ = w.Write([]byte(automationJSON))
	})

	if _, err := c.UpdateAutomation(context.Background(), "aut_1", AutomationFields{Name: "Welcome"}); err != nil {
		t.Fatalf("UpdateAutomation: %v", err)
	}
}

func TestAutomationActions(t *testing.T) {
	var got []string
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		if r.ContentLength > 0 {
			t.Errorf("%s sent a body", r.URL.Path)
		}
		if r.Method == http.MethodDelete {
			_, _ = w.Write([]byte(`{"object":"automation","id":"aut_1","deleted":true}`))
			return
		}
		_, _ = w.Write([]byte(automationJSON))
	})
	ctx := context.Background()
	for _, call := range []func(context.Context, string) (*Automation, error){c.PublishAutomation, c.ActivateAutomation, c.PauseAutomation, c.ArchiveAutomation} {
		if _, err := call(ctx, "aut_1"); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.DeleteAutomation(ctx, "aut_1"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"POST /v1/automations/aut_1/publish",
		"POST /v1/automations/aut_1/activate",
		"POST /v1/automations/aut_1/pause",
		"POST /v1/automations/aut_1/archive",
		"DELETE /v1/automations/aut_1",
	}
	if len(got) != len(want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("calls = %v, want %v", got, want)
		}
	}
}

func TestAutomationErrorCarriesIssues(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":"The automation cannot be published yet","code":"invalid_definition","issues":[{"path":"steps[1].config","code":"missing_unsubscribe","message":"Add {{unsubscribe_url}} to the email body"}]}`))
	})

	_, err := c.PublishAutomation(context.Background(), "aut_1")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v", err)
	}
	if apiErr.Code != "invalid_definition" || len(apiErr.Issues) != 1 || apiErr.Issues[0].Path != "steps[1].config" || apiErr.Issues[0].Code != "missing_unsubscribe" {
		t.Fatalf("unexpected error: %+v", apiErr)
	}
}

func TestDeleteAutomationNotDeletable(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"Only a draft that never ran, or an archived automation, can be deleted. Pause and archive it first.","code":"not_deletable"}`))
	})

	err := c.DeleteAutomation(context.Background(), "aut_1")
	if ErrorCode(err) != AutomationNotDeletableCode {
		t.Fatalf("error = %v, want code %s", err, AutomationNotDeletableCode)
	}
}

// CheckAutomations tells a team without automations (404 everywhere) from
// one that has them.
func TestCheckAutomations(t *testing.T) {
	off := false
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/automations" || r.URL.Query().Get("limit") != "1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		if off {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","has_more":false,"data":[]}`))
	})
	if err := c.CheckAutomations(context.Background()); err != nil {
		t.Fatalf("CheckAutomations: %v", err)
	}
	off = true
	if err := c.CheckAutomations(context.Background()); !IsNotFound(err) {
		t.Fatalf("CheckAutomations with automations off = %v, want a 404", err)
	}
}
