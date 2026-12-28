package provider

import "testing"

func TestTopicLifecycle(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_topic")

	cfg := map[string]any{
		"name":                        "Product updates",
		"description":                 "New features, about once a month",
		"default_subscription":        "opt_out",
		"subscribe_existing_contacts": true,
	}
	r.mustApply(cfg)
	id := r.str("id")
	if got := api.topics[id]; got == nil || got.Name != "Product updates" || got.Visibility != "private" {
		t.Fatalf("topic in the API: %+v", got)
	}
	if r.str("visibility") != "private" || !r.boolean("subscribe_existing_contacts") || r.str("created_at") == "<null>" {
		t.Fatalf("unexpected state: %s", r.state)
	}

	// Rename, publish on the preference page and clear the description, in place.
	cfg = map[string]any{"name": "News", "default_subscription": "opt_out", "visibility": "public", "subscribe_existing_contacts": true}
	r.mustApply(cfg)
	if r.str("id") != id || api.topics[id].Description != nil || api.topics[id].Visibility != "public" || api.topics[id].Name != "News" {
		t.Fatalf("update: state %s, API %+v", r.state, api.topics[id])
	}

	// A rename in the dashboard is drift, and the apply renames it back.
	api.topics[id].Name = "Renamed in the dashboard"
	r.requirePlannedChange(cfg)
	if r.str("name") != "Renamed in the dashboard" {
		t.Fatalf("refresh did not pick up the rename: %s", r.state)
	}
	r.mustApply(cfg)
	if api.topics[id].Name != "News" {
		t.Fatalf("name in the API = %q", api.topics[id].Name)
	}

	// With visibility omitted, a change made in the dashboard is kept.
	omitted := map[string]any{"name": "News", "default_subscription": "opt_out", "subscribe_existing_contacts": true}
	api.topics[id].Visibility = "private"
	r.requireEmptyPlan(omitted)

	// Import reads everything back; subscribe_existing_contacts is create-only.
	imp := h.resource("smtpfast_topic")
	requireNoDiags(t, "import", imp.importID(id))
	for _, attr := range []string{"id", "name", "description", "default_subscription", "visibility", "created_at"} {
		if !imp.get(attr).Equal(r.get(attr)) {
			t.Errorf("imported %s = %s, want %s", attr, imp.get(attr), r.get(attr))
		}
	}
	if imp.boolean("subscribe_existing_contacts") {
		t.Errorf("imported subscribe_existing_contacts = true, want false")
	}
	imp.requireEmptyPlan(map[string]any{"name": "News", "default_subscription": "opt_out"})

	// Changing the default subscription replaces the topic.
	p := r.requirePlannedChange(map[string]any{"name": "News", "default_subscription": "opt_in"})
	if len(p.requiresReplace) != 1 || p.requiresReplace[0].String() != `AttributeName("default_subscription")` {
		t.Fatalf("requires replace = %v", p.requiresReplace)
	}

	requireNoDiags(t, "destroy", r.destroy())
	if _, ok := api.topics[id]; ok {
		t.Fatal("topic still in the API after destroy")
	}

	// Deleted outside Terraform: the refresh drops it from state.
	imp.refresh()
	if !imp.state.IsNull() {
		t.Fatalf("state after the topic was deleted: %s", imp.state)
	}
}

func TestTopicValidation(t *testing.T) {
	_, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_topic")

	requireErrorContaining(t, r.validate(map[string]any{"name": "News", "default_subscription": "opt_in", "subscribe_existing_contacts": true}), `needs default_subscription = "opt_out"`)
	requireErrorContaining(t, r.validate(map[string]any{"name": "News ", "default_subscription": "opt_in"}), "leading or trailing whitespace")
	requireErrorContaining(t, r.validate(map[string]any{"name": "News", "default_subscription": "sometimes"}), "value must be one of")
	requireErrorContaining(t, r.validate(map[string]any{"name": "News", "default_subscription": "opt_in", "visibility": "hidden"}), "value must be one of")
}

// A topic an active automation uses cannot be deleted, and the error says why.
func TestTopicDeleteInUse(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_topic")
	r.mustApply(map[string]any{"name": "News", "default_subscription": "opt_in"})
	id := r.str("id")
	api.automation["aut_9"] = &fakeAutomation{ID: "aut_9", Status: "active", Published: map[string]any{"settings": map[string]any{"topic_id": id}}}

	requireErrorContaining(t, r.destroy(), "Remove it from those first")
	if _, ok := api.topics[id]; !ok {
		t.Fatal("topic deleted although in use")
	}
}

func TestTopicDataSource(t *testing.T) {
	_, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_topic")
	r.mustApply(map[string]any{"name": "News", "description": "Monthly", "default_subscription": "opt_in", "visibility": "public"})
	id := r.str("id")

	byName, diags := h.readDataSource("smtpfast_topic", map[string]any{"name": "News"})
	requireNoDiags(t, "read by name", diags)
	if got := getPath(t, byName, "id"); !got.Equal(r.get("id")) {
		t.Fatalf("id by name = %s, want %s", got, id)
	}
	byID, diags := h.readDataSource("smtpfast_topic", map[string]any{"id": id})
	requireNoDiags(t, "read by id", diags)
	for _, attr := range []string{"name", "description", "default_subscription", "visibility", "created_at"} {
		if !getPath(t, byID, attr).Equal(r.get(attr)) {
			t.Errorf("%s by id = %s, want %s", attr, getPath(t, byID, attr), r.get(attr))
		}
	}

	_, diags = h.readDataSource("smtpfast_topic", map[string]any{"name": "Nobody"})
	requireErrorContaining(t, diags, `No topic named "Nobody"`)
	_, diags = h.readDataSource("smtpfast_topic", map[string]any{"name": "News", "id": id})
	requireErrorContaining(t, diags, "Invalid Attribute Combination")
}
