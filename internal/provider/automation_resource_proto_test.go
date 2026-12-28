package provider

import (
	"reflect"
	"strings"
	"testing"
)

// welcomeAutomation is a configuration for a two-email welcome series, the
// way jsonencode() writes its JSON (compact, keys sorted).
func welcomeAutomation(subject string, extra map[string]any) map[string]any {
	cfg := map[string]any{
		"name": "Welcome series",
		"steps": []map[string]any{
			{"key": "trigger", "type": "trigger", "config": `{"form_id":"form_1","type":"form_confirmed"}`},
			{"key": "welcome", "type": "send_email", "config": `{"markdown":"Thanks for joining.\n\n[Unsubscribe]({{unsubscribe_url}})","subject":"` + subject + `"}`},
			{"key": "wait", "type": "delay", "config": `{"duration":"2 days"}`},
			{"key": "tips", "type": "send_email", "config": `{"markdown":"Three tips.\n\n[Unsubscribe]({{unsubscribe_url}})","subject":"Three tips"}`},
		},
		"connections": []map[string]any{
			{"from": "trigger", "to": "welcome"},
			{"from": "welcome", "to": "wait"},
			{"from": "wait", "to": "tips"},
		},
		"settings": `{"from":"Acme <hello@mail.example.com>"}`,
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return cfg
}

func takeCalls(api *fakeAPI) []string {
	calls := api.automationCalls
	api.automationCalls = nil
	return calls
}

func requireCalls(t *testing.T, api *fakeAPI, want ...string) {
	t.Helper()
	got := takeCalls(api)
	// Refreshes are GETs; only the order of the writes matters here.
	writes := []string{}
	for _, c := range got {
		if c != "GET" {
			writes = append(writes, c)
		}
	}
	if len(want) == 0 {
		want = []string{}
	}
	if !reflect.DeepEqual(writes, want) {
		t.Fatalf("automation writes = %q, want %q", writes, want)
	}
}

func TestAutomationLifecycle(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")

	// Create writes a draft, publishes it, then activates it.
	cfg := welcomeAutomation("Welcome to Acme", nil)
	r.mustApply(cfg)
	requireCalls(t, api, "POST", "POST publish", "POST activate")
	id := r.str("id")
	a := api.automation[id]
	if a.Status != "active" || a.Version != 1 || a.Unpublished {
		t.Fatalf("automation in the API: %+v", a)
	}
	if !r.boolean("active") || r.str("status") != "active" || r.boolean("has_unpublished_changes") || r.get("published_version").String() != "tftypes.Number<\"1\">" {
		t.Fatalf("unexpected state: %s", r.state)
	}
	// The API added max_late_hours, the settings defaults and the
	// connection types; the configured text is kept, so there is no diff.
	if got := r.str("steps.1.config"); strings.Contains(got, "max_late_hours") {
		t.Fatalf("steps.1.config = %s, want the configured text", got)
	}

	// A step change writes the draft and publishes a new version; the
	// automation stays active.
	cfg = welcomeAutomation("Welcome aboard", nil)
	r.mustApply(cfg)
	requireCalls(t, api, "PATCH", "POST publish")
	if a.Version != 2 || a.Status != "active" {
		t.Fatalf("after the step change: %+v", a)
	}
	if subject := a.Published["steps"].([]any)[1].(map[string]any)["config"].(map[string]any)["subject"]; subject != "Welcome aboard" {
		t.Fatalf("published subject = %v", subject)
	}

	// A rename leaves the draft alone: no new version.
	cfg = welcomeAutomation("Welcome aboard", map[string]any{"name": "Welcome emails", "description": "For new subscribers"})
	r.mustApply(cfg)
	requireCalls(t, api, "PATCH")
	if a.Version != 2 || a.Name != "Welcome emails" || a.Description == nil {
		t.Fatalf("after the rename: %+v", a)
	}

	// Settings removed from the configuration go back to the defaults.
	noSettings := welcomeAutomation("Welcome aboard", map[string]any{"name": "Welcome emails", "description": "For new subscribers", "settings": nil})
	r.mustApply(noSettings)
	requireCalls(t, api, "PATCH", "POST publish")
	if _, ok := a.Draft["settings"].(map[string]any)["from"]; ok {
		t.Fatalf("settings still have from: %v", a.Draft["settings"])
	}
	r.mustApply(cfg)
	requireCalls(t, api, "PATCH", "POST publish")

	requireNoDiags(t, "destroy", r.destroy())
	requireCalls(t, api, "DELETE", "POST pause", "POST archive")
}

func TestAutomationDrift(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")
	cfg := welcomeAutomation("Welcome to Acme", nil)
	r.mustApply(cfg)
	id := r.str("id")
	a := api.automation[id]
	takeCalls(api)

	// An email edited in the dashboard and saved as a draft: the refresh
	// shows that step as the API has it, and the apply writes the
	// configuration back and publishes it.
	edited := fakeCopyJSON(a.Draft)
	edited["steps"].([]any)[1].(map[string]any)["config"].(map[string]any)["subject"] = "Edited in the dashboard"
	a.Draft, a.Unpublished = edited, true
	r.requirePlannedChange(cfg)
	if got := r.str("steps.1.config"); !strings.Contains(got, "Edited in the dashboard") || !strings.Contains(got, `"max_late_hours":72`) {
		t.Fatalf("steps.1.config after the refresh = %s", got)
	}
	if got := r.str("steps.2.config"); got != `{"duration":"2 days"}` {
		t.Fatalf("an unchanged step lost its configured text: %s", got)
	}
	if !r.boolean("has_unpublished_changes") {
		t.Fatal("has_unpublished_changes = false after a dashboard edit")
	}
	r.mustApply(cfg)
	requireCalls(t, api, "PATCH", "POST publish")
	if subject := a.Published["steps"].([]any)[1].(map[string]any)["config"].(map[string]any)["subject"]; subject != "Welcome to Acme" {
		t.Fatalf("published subject = %v", subject)
	}

	// A draft marked unpublished with the same content (a save in the
	// dashboard) plans a publish and nothing else.
	a.Unpublished = true
	r.requirePlannedChange(cfg)
	r.mustApply(cfg)
	requireCalls(t, api, "POST publish")

	// Settings changed in the dashboard are drift too.
	a.Draft["settings"].(map[string]any)["reentry"] = "every_time"
	r.requirePlannedChange(cfg)
	r.mustApply(cfg)
	requireCalls(t, api, "PATCH", "POST publish")
	if got := a.Draft["settings"].(map[string]any)["reentry"]; got != "once" {
		t.Fatalf("reentry = %v after the apply", got)
	}

	// Paused in the dashboard: kept while active is omitted.
	manual := "manual"
	a.Status, a.PausedReason = "paused", &manual
	r.requireEmptyPlan(cfg)
	if r.boolean("active") || r.str("status") != "paused" || r.str("paused_reason") != "manual" {
		t.Fatalf("state after the pause: %s", r.state)
	}
	// Setting active = true resumes it.
	active := welcomeAutomation("Welcome to Acme", map[string]any{"active": true})
	r.mustApply(active)
	requireCalls(t, api, "POST activate")
	// active = false pauses it again.
	paused := welcomeAutomation("Welcome to Acme", map[string]any{"active": false})
	r.mustApply(paused)
	requireCalls(t, api, "POST pause")
	if a.Status != "paused" {
		t.Fatalf("status = %s, want paused", a.Status)
	}

	// Archived outside Terraform: read-only for good, so the next plan
	// creates a new one.
	a.Status = "archived"
	requireNoDiags(t, "refresh", r.refresh())
	if !r.state.IsNull() {
		t.Fatalf("state after the archive: %s", r.state)
	}

	// Deleted outside Terraform: the same.
	r2 := h.resource("smtpfast_automation")
	r2.mustApply(cfg)
	delete(api.automation, r2.str("id"))
	requireNoDiags(t, "refresh", r2.refresh())
	if !r2.state.IsNull() {
		t.Fatalf("state after the delete: %s", r2.state)
	}
}

func TestAutomationImport(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")
	cfg := welcomeAutomation("Welcome to Acme", map[string]any{"settings": nil})
	r.mustApply(cfg)
	id := r.str("id")
	takeCalls(api)

	imp := h.resource("smtpfast_automation")
	requireNoDiags(t, "import", imp.importID(id))
	for _, attr := range []string{"id", "name", "active", "status", "published_version", "has_unpublished_changes", "created_at", "updated_at", "connections", "settings"} {
		if !imp.get(attr).Equal(r.get(attr)) {
			t.Errorf("imported %s = %s, want %s", attr, imp.get(attr), r.get(attr))
		}
	}
	// Import has no earlier definition to compare with, so steps come back
	// as the API stores them: an email with its default max_late_hours.
	if got := imp.str("steps.1.config"); !strings.Contains(got, `"max_late_hours":72`) {
		t.Fatalf("imported steps.1.config = %s", got)
	}
	// The first apply writes the configured text and publishes it (the
	// API makes a new version of the same content), and the plan is empty
	// after it.
	imp.mustApply(cfg)
	requireCalls(t, api, "PATCH", "POST publish")
	if api.automation[id].Version != 2 {
		t.Fatalf("version = %d, want 2", api.automation[id].Version)
	}
}

func TestAutomationInactive(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")

	// With active = false the draft is published but not started.
	cfg := welcomeAutomation("Welcome to Acme", map[string]any{"active": false})
	r.mustApply(cfg)
	requireCalls(t, api, "POST", "POST publish")
	if r.boolean("active") || r.str("status") != "draft" || r.str("activated_at") != "<null>" {
		t.Fatalf("unexpected state: %s", r.state)
	}

	// It never ran, so destroy deletes it.
	requireNoDiags(t, "destroy", r.destroy())
	requireCalls(t, api, "DELETE")
	if len(api.automation) != 0 {
		t.Fatalf("automations left: %v", api.automation)
	}
}

// A create whose publish the API refuses keeps the draft in state, tainted
// as Terraform does, so the next apply replaces it: the draft never ran, so
// it is deleted outright.
func TestAutomationCreatePublishRefused(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")

	bad := welcomeAutomation("Welcome", nil)
	bad["steps"].([]map[string]any)[3]["config"] = `{"markdown":"No link","subject":"Tips"}`
	diags := r.apply(bad)
	requireErrorContaining(t, diags, "Error publishing automation")
	requireErrorContaining(t, diags, "steps[3].config: Add {{unsubscribe_url}} to the email body")
	requireCalls(t, api, "POST", "POST publish")
	if r.state.IsNull() || !r.tainted || r.boolean("active") || !r.boolean("has_unpublished_changes") {
		t.Fatalf("state after the refused publish: %s", r.state)
	}
	first := r.str("id")

	r.mustApply(welcomeAutomation("Welcome", nil))
	requireCalls(t, api, "DELETE", "POST", "POST publish", "POST activate")
	if _, ok := api.automation[first]; ok {
		t.Fatal("the refused draft was not deleted")
	}
	if api.automation[r.str("id")].Status != "active" {
		t.Fatalf("after the fix: %+v", api.automation[r.str("id")])
	}
}

// An update whose publish the API refuses keeps the written draft in state
// as unpublished, so the next apply publishes it, in place. The automation
// keeps running its published version meanwhile.
func TestAutomationUpdatePublishRefused(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")
	r.mustApply(welcomeAutomation("Welcome", nil))
	id := r.str("id")
	takeCalls(api)

	bad := welcomeAutomation("Welcome", nil)
	bad["steps"].([]map[string]any)[3]["config"] = `{"markdown":"No link","subject":"Tips"}`
	requireErrorContaining(t, r.apply(bad), "Error publishing automation")
	requireCalls(t, api, "PATCH", "POST publish")
	if r.tainted || !r.boolean("has_unpublished_changes") || api.automation[id].Status != "active" || api.automation[id].Version != 1 {
		t.Fatalf("after the refused publish: state %s, API %+v", r.state, api.automation[id])
	}

	// Paused in the dashboard meanwhile: no status change was pending, so
	// the pause is kept while the fix is published.
	manual := "manual"
	api.automation[id].Status, api.automation[id].PausedReason = "paused", &manual
	r.mustApply(welcomeAutomation("Welcome", nil))
	requireCalls(t, api, "PATCH", "POST publish")
	if a := api.automation[id]; a.Status != "paused" || a.Version != 2 || r.str("id") != id {
		t.Fatalf("after the fix: state %s, API %+v", r.state, a)
	}
}

func TestAutomationActivationRefused(t *testing.T) {
	api, url := newFakeAPI(t)
	api.automationLimit = 1
	api.automation["aut_other"] = &fakeAutomation{ID: "aut_other", Status: "active"}
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")

	// A refused activation on create: replaced on the next apply.
	cfg := welcomeAutomation("Welcome", nil)
	requireErrorContaining(t, r.apply(cfg), "allows 1 active automation")
	if !r.tainted || r.boolean("active") || r.str("status") != "draft" || r.boolean("has_unpublished_changes") {
		t.Fatalf("state after the refused activation: %s", r.state)
	}
	api.automation["aut_other"].Status = "paused"
	r.mustApply(cfg)
	requireCalls(t, api, "POST", "POST publish", "POST activate", "DELETE", "POST", "POST publish", "POST activate")

	// A refused activation on update stays pending: the next plan
	// activates it, and only that, even with active omitted.
	id := r.str("id")
	off := welcomeAutomation("Welcome", map[string]any{"active": false})
	r.mustApply(off)
	api.automation["aut_other"].Status = "active"
	takeCalls(api)
	on := welcomeAutomation("Welcome", map[string]any{"active": true})
	requireErrorContaining(t, r.apply(on), "allows 1 active automation")
	r.requirePlannedChange(cfg)
	api.automation["aut_other"].Status = "paused"
	r.mustApply(cfg)
	requireCalls(t, api, "POST activate", "POST activate")
	if r.str("id") != id || api.automation[id].Status != "active" {
		t.Fatalf("after the retry: state %s, API %+v", r.state, api.automation[id])
	}

	// A pause for a suspension is lifted by support only.
	suspended := "account_suspended"
	a := api.automation[id]
	a.Status, a.PausedReason = "paused", &suspended
	requireErrorContaining(t, r.apply(on), "Contact support")
}

// The activation a failed apply wanted, done in the dashboard instead, is no
// longer pending: a later pause in the dashboard is kept.
func TestAutomationPendingActivationDoneElsewhere(t *testing.T) {
	api, url := newFakeAPI(t)
	api.automationLimit = 1
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")
	r.mustApply(welcomeAutomation("Welcome", map[string]any{"active": false}))
	api.automation["aut_other"] = &fakeAutomation{ID: "aut_other", Status: "active"}
	requireErrorContaining(t, r.apply(welcomeAutomation("Welcome", map[string]any{"active": true})), "allows 1 active automation")

	cfg := welcomeAutomation("Welcome", nil)
	a := api.automation[r.str("id")]
	api.automation["aut_other"].Status = "paused"
	a.Status = "active"
	r.requireEmptyPlan(cfg)

	manual := "manual"
	a.Status, a.PausedReason = "paused", &manual
	r.requireEmptyPlan(cfg)
}

// A saved plan applied after the draft changed in the dashboard does not
// publish that change.
func TestAutomationSavedPlanDraftChanged(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")
	r.mustApply(welcomeAutomation("Welcome", nil))
	a := api.automation[r.str("id")]
	takeCalls(api)

	renamed := welcomeAutomation("Welcome", map[string]any{"name": "Welcome emails"})
	p := r.plan(renamed)
	requireNoDiags(t, "plan", p.diags)

	edited := fakeCopyJSON(a.Draft)
	edited["steps"].([]any)[1].(map[string]any)["config"].(map[string]any)["subject"] = "Edited after the plan"
	a.Draft, a.Unpublished = edited, true

	requireErrorContaining(t, r.applyPlan(renamed, p), "changed outside Terraform after the plan")
	requireCalls(t, api, "PATCH")
	if a.Version != 1 {
		t.Fatalf("the dashboard edit was published: version %d", a.Version)
	}
	// The next plan shows the edit, and applying it puts the configuration back.
	r.requirePlannedChange(renamed)
	if !strings.Contains(r.str("steps.1.config"), "Edited after the plan") {
		t.Fatalf("refresh did not show the edit: %s", r.str("steps.1.config"))
	}
	r.mustApply(renamed)
	requireCalls(t, api, "PATCH", "POST publish")
}

// A saved plan applied after a pause in the dashboard does not resume it.
func TestAutomationSavedPlanStatusChanged(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")
	r.mustApply(welcomeAutomation("Welcome", nil))
	a := api.automation[r.str("id")]
	takeCalls(api)

	changed := welcomeAutomation("Welcome back", nil)
	p := r.plan(changed)
	requireNoDiags(t, "plan", p.diags)
	manual := "manual"
	a.Status, a.PausedReason = "paused", &manual

	requireErrorContaining(t, r.applyPlan(changed, p), "paused or started since the plan")
	requireCalls(t, api, "PATCH")
	if a.Status != "paused" {
		t.Fatalf("status = %s, want paused", a.Status)
	}
	// The written draft is published on the next apply; the pause is kept.
	r.mustApply(changed)
	requireCalls(t, api, "POST publish")
	if a.Status != "paused" || a.Version != 2 {
		t.Fatalf("after the next apply: %+v", a)
	}
}

// A team whose automations are turned off answers 404 everywhere. That is
// not a deleted automation: state is kept and the refresh and destroy fail.
func TestAutomationsTurnedOffLater(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")
	r.mustApply(welcomeAutomation("Welcome", nil))

	api.automationsOff = true
	requireErrorContaining(t, r.refresh(), "Automations are not available to this team")
	if r.state.IsNull() {
		t.Fatal("state dropped")
	}
	requireErrorContaining(t, r.destroy(), "Automations are not available to this team")
	if r.state.IsNull() {
		t.Fatal("state dropped by a destroy that did nothing")
	}
}

func TestAutomationsOff(t *testing.T) {
	api, url := newFakeAPI(t)
	api.automationsOff = true
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")
	requireErrorContaining(t, r.apply(welcomeAutomation("Welcome", nil)), "teams that do not have them turned on")
	if !r.state.IsNull() {
		t.Fatalf("state after a refused create: %s", r.state)
	}
}

func TestAutomationDraftRefused(t *testing.T) {
	api, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")
	cfg := welcomeAutomation("Welcome", nil)
	cfg["steps"].([]map[string]any)[2]["config"] = nil
	diags := r.apply(cfg)
	requireErrorContaining(t, diags, "Error creating automation")
	requireErrorContaining(t, diags, "steps[2].config.duration")
	if len(api.automation) != 0 || !r.state.IsNull() {
		t.Fatalf("a refused draft left %v / %s", api.automation, r.state)
	}
}

func TestAutomationValidation(t *testing.T) {
	_, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")

	cases := []struct {
		name   string
		mutate func(map[string]any)
		want   string
	}{
		{"duplicate key", func(c map[string]any) { c["steps"].([]map[string]any)[3]["key"] = "welcome" }, `Two steps use the key "welcome"`},
		{"two triggers", func(c map[string]any) { c["steps"].([]map[string]any)[2]["type"] = "trigger" }, "exactly one step of type \"trigger\", found 2"},
		{"no trigger", func(c map[string]any) { c["steps"].([]map[string]any)[0]["type"] = "delay" }, "found 0"},
		{"config not JSON", func(c map[string]any) { c["steps"].([]map[string]any)[2]["config"] = `{duration = "2 days"}` }, "must be a JSON object"},
		{"config a list", func(c map[string]any) { c["steps"].([]map[string]any)[2]["config"] = `["2 days"]` }, "must be a JSON object"},
		{"settings not an object", func(c map[string]any) { c["settings"] = `"once"` }, "must be a JSON object"},
		{"bad key", func(c map[string]any) { c["steps"].([]map[string]any)[2]["key"] = "Wait" }, "lowercase letters"},
		{"bad step type", func(c map[string]any) { c["steps"].([]map[string]any)[2]["type"] = "sleep" }, "value must be one of"},
		{"bad connection type", func(c map[string]any) { c["connections"].([]map[string]any)[0]["type"] = "maybe" }, "value must be one of"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := welcomeAutomation("Welcome", nil)
			tc.mutate(cfg)
			requireErrorContaining(t, r.validate(cfg), tc.want)
		})
	}

	cfg0 := welcomeAutomation("Welcome", nil)
	cfg0["steps"].([]map[string]any)[2]["config"] = `{"duration":"2 days"}}`
	requireErrorContaining(t, r.validate(cfg0), "must be a JSON object")

	// An unknown step type (from another resource) is checked at apply.
	cfg := welcomeAutomation("Welcome", nil)
	cfg["steps"].([]map[string]any)[2]["type"] = unknownValue{}
	if d := r.validate(cfg); hasErrorDiag(d) {
		t.Fatalf("unknown type refused at validate: %s", diagText(d))
	}
}

// A step config that comes from another resource is unknown at plan time.
func TestAutomationUnknownConfigAtPlan(t *testing.T) {
	_, url := newFakeAPI(t)
	h := newProtoHarness(t, url)
	r := h.resource("smtpfast_automation")
	cfg := welcomeAutomation("Welcome", nil)
	cfg["steps"].([]map[string]any)[0]["config"] = unknownValue{}
	p := r.plan(cfg)
	requireNoDiags(t, "plan", p.diags)
	if getPath(t, p.planned, "steps.0.config").IsKnown() {
		t.Fatal("steps.0.config is known in the plan")
	}
	var unpublished bool
	_ = getPath(t, p.planned, "has_unpublished_changes").As(&unpublished)
	if unpublished {
		t.Fatal("has_unpublished_changes planned true on create")
	}
}
