package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/smtpfast/terraform-provider-smtpfast/internal/client"
)

var (
	_ resource.Resource                   = &automationResource{}
	_ resource.ResourceWithConfigure      = &automationResource{}
	_ resource.ResourceWithImportState    = &automationResource{}
	_ resource.ResourceWithValidateConfig = &automationResource{}
	_ resource.ResourceWithModifyPlan     = &automationResource{}
)

var (
	automationStepTypes       = []string{"trigger", "send_email", "delay", "wait_until", "wait_for", "condition", "add_to_segment", "remove_from_segment"}
	automationConnectionTypes = []string{"default", "condition_met", "condition_not_met", "event_received", "timeout"}
	automationStepKeyRegexp   = regexp.MustCompile(`^[a-z0-9_-]{1,40}$`)
)

// automationMaxSteps is the API's limit on steps besides the trigger.
const automationMaxSteps = 25

// automationDefinitionKey is the private state key holding the definition
// the API returned at the last apply or refresh. A refresh compares the API's
// definition with it, not with the configuration, because the API stores a
// normalised form (defaults added, empty fields dropped).
const automationDefinitionKey = "definition"

// automationPendingActiveKey holds, in private state, the active value an
// apply wanted while it publishes and activates or pauses. The apply removes
// it once done, so it is left only by an apply that failed part way, and the
// next plan then finishes the job. See automationActiveModifier.
const automationPendingActiveKey = "pending_active"

// NewAutomationResource returns a new smtpfast_automation resource.
func NewAutomationResource() resource.Resource {
	return &automationResource{}
}

type automationResource struct {
	client *client.Client
}

type automationResourceModel struct {
	ID                    types.String `tfsdk:"id"`
	Name                  types.String `tfsdk:"name"`
	Description           types.String `tfsdk:"description"`
	Steps                 types.List   `tfsdk:"steps"`
	Connections           types.List   `tfsdk:"connections"`
	Settings              types.String `tfsdk:"settings"`
	Active                types.Bool   `tfsdk:"active"`
	Status                types.String `tfsdk:"status"`
	PausedReason          types.String `tfsdk:"paused_reason"`
	PublishedVersion      types.Int64  `tfsdk:"published_version"`
	HasUnpublishedChanges types.Bool   `tfsdk:"has_unpublished_changes"`
	ActivatedAt           types.String `tfsdk:"activated_at"`
	CreatedAt             types.String `tfsdk:"created_at"`
	UpdatedAt             types.String `tfsdk:"updated_at"`
}

type automationStepModel struct {
	Key    types.String `tfsdk:"key"`
	Type   types.String `tfsdk:"type"`
	Config types.String `tfsdk:"config"`
}

type automationConnectionModel struct {
	From types.String `tfsdk:"from"`
	To   types.String `tfsdk:"to"`
	Type types.String `tfsdk:"type"`
}

var (
	automationStepObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"key":    types.StringType,
		"type":   types.StringType,
		"config": types.StringType,
	}}
	automationConnectionObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"from": types.StringType,
		"to":   types.StringType,
		"type": types.StringType,
	}}
)

func (r *automationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_automation"
}

func (r *automationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An automation: a trigger and the steps that follow it, such as a welcome series for a signup form (Resend-compatible steps and connections). " +
			"Available to teams with automations turned on.\n\n" +
			"An automation has a draft and a published version, and runs use the published one. Every apply writes the draft and publishes it, " +
			"which checks it in full (a subject, a body with `{{unsubscribe_url}}` and a verified sender for every email; segments, topics, forms and templates of this team). " +
			"With `active = true` (the default on create) the apply then activates it, and from then on it emails real people. " +
			"Runs already in progress keep the version they started with; new runs use the new one.\n\n" +
			"A change made outside Terraform (in the dashboard or through the API) shows up in the next plan, and so does a draft saved there but not published: the apply publishes it again. " +
			"Pausing in the dashboard is kept while `active` is omitted from the configuration.\n\n" +
			"Destroying deletes the automation when it never ran. One that has run is paused and archived instead: its live runs exit, and it stays in SMTPfast, read-only, with its runs and numbers. " +
			"An automation archived outside Terraform is planned again as a new one.\n\n" +
			"Needs a provider API key with the `email:send` and `email:read` scopes and no inbox, recipient, send or domain limits.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Unique identifier of the automation.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name of the automation, up to 200 characters. Updates in place.",
				Required:            true,
				Validators:          trimmedLine(200),
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "What the automation is for, up to 1,000 characters. Omit it for none.",
				Optional:            true,
				Validators:          []validator.String{jsLengthBetween(1, 1000), trimmed()},
			},
			"steps": schema.ListNestedAttribute{
				MarkdownDescription: "The steps: exactly one `trigger` step and up to 25 more. See the [automations docs](https://smtpfa.st/docs/automations) for each type's `config`.",
				Required:            true,
				Validators:          []validator.List{listvalidator.SizeBetween(1, automationMaxSteps+1)},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"key": schema.StringAttribute{
							MarkdownDescription: "Names the step in `connections`, such as `welcome`. 1 to 40 lowercase letters, digits, `_` or `-`, unique in the automation.",
							Required:            true,
							Validators: []validator.String{
								stringvalidator.RegexMatches(automationStepKeyRegexp, "must be 1 to 40 lowercase letters, digits, _ or -"),
							},
						},
						"type": schema.StringAttribute{
							MarkdownDescription: "One of `trigger`, `send_email`, `delay`, `wait_until`, `wait_for`, `condition`, `add_to_segment` and `remove_from_segment`.",
							Required:            true,
							Validators:          []validator.String{stringvalidator.OneOf(automationStepTypes...)},
						},
						"config": schema.StringAttribute{
							MarkdownDescription: "The step's settings as a JSON object, usually written with `jsonencode()`, such as `jsonencode({ duration = \"2 days\" })` for a `delay`. " +
								"Omit it for `{}`. A `trigger` step without one is a manual trigger.",
							Optional:   true,
							Validators: []validator.String{jsonObject()},
						},
					},
				},
			},
			"connections": schema.ListNestedAttribute{
				MarkdownDescription: "How the steps link up, by key: the automation is a tree that starts at the trigger. Omit it for a trigger alone.",
				Optional:            true,
				Validators:          []validator.List{listvalidator.SizeAtMost(automationMaxSteps)},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"from": schema.StringAttribute{
							MarkdownDescription: "Key of the step the connection leaves.",
							Required:            true,
						},
						"to": schema.StringAttribute{
							MarkdownDescription: "Key of the step it leads to.",
							Required:            true,
						},
						"type": schema.StringAttribute{
							MarkdownDescription: "`default` (the default), `condition_met` and `condition_not_met` out of a `condition` step, or `event_received` and `timeout` out of a `wait_for` step.",
							Optional:            true,
							Computed:            true,
							Default:             stringdefault.StaticString("default"),
							Validators:          []validator.String{stringvalidator.OneOf(automationConnectionTypes...)},
						},
					},
				},
			},
			"settings": schema.StringAttribute{
				MarkdownDescription: "Re-entry, goal, exits, send window, and the default sender, topic and tracking, as a JSON object written with `jsonencode()`, " +
					"such as `jsonencode({ reentry = \"once\", from = \"Acme <hello@mail.example.com>\" })`. Omit it for the defaults.",
				Optional:   true,
				Validators: []validator.String{jsonObject()},
			},
			"active": schema.BoolAttribute{
				MarkdownDescription: "Whether the automation runs. `true` activates it after publishing (or resumes it when paused); `false` pauses it, or leaves a new one published but not started. " +
					"`true` when Terraform creates the automation; when omitted afterwards, a pause or start made in the dashboard is kept.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{automationActiveModifier{}},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`draft` until the automation is first activated, then `active` or `paused`.",
				Computed:            true,
			},
			"paused_reason": schema.StringAttribute{
				MarkdownDescription: "Why a paused automation is paused, such as `manual`, or null. A pause for a suspension is lifted by support only.",
				Computed:            true,
			},
			"published_version": schema.Int64Attribute{
				MarkdownDescription: "Number of the published version that new runs use, or null before the first publish.",
				Computed:            true,
			},
			"has_unpublished_changes": schema.BoolAttribute{
				MarkdownDescription: "Whether the draft differs from the published version. Terraform publishes after every apply, so this is `false` unless the draft was changed outside Terraform.",
				Computed:            true,
			},
			"activated_at": schema.StringAttribute{
				MarkdownDescription: "When the automation was first activated (RFC 3339), or null.",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "Creation timestamp (RFC 3339).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "When the automation last changed (RFC 3339).",
				Computed:            true,
			},
		},
	}
}

// ValidateConfig checks what single attribute validators cannot: one trigger
// step and unique step keys.
func (r *automationResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var steps types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("steps"), &steps)...)
	if resp.Diagnostics.HasError() || steps.IsNull() || steps.IsUnknown() {
		return
	}
	var models []automationStepModel
	resp.Diagnostics.Append(steps.ElementsAs(ctx, &models, true)...)
	if resp.Diagnostics.HasError() {
		return
	}
	seen := map[string]bool{}
	triggers, allTypesKnown := 0, true
	for i, s := range models {
		if !s.Key.IsUnknown() && !s.Key.IsNull() {
			if seen[s.Key.ValueString()] {
				resp.Diagnostics.AddAttributeError(path.Root("steps").AtListIndex(i).AtName("key"), "Duplicate step key",
					fmt.Sprintf("Two steps use the key %q.", s.Key.ValueString()))
			}
			seen[s.Key.ValueString()] = true
		}
		switch {
		case s.Type.IsUnknown():
			allTypesKnown = false
		case s.Type.ValueString() == "trigger":
			triggers++
		}
	}
	if allTypesKnown && triggers != 1 {
		resp.Diagnostics.AddAttributeError(path.Root("steps"), "Invalid steps",
			fmt.Sprintf("An automation has exactly one step of type \"trigger\", found %d.", triggers))
	}
}

// ModifyPlan plans has_unpublished_changes as false, since every apply
// publishes. A draft saved outside Terraform but not published therefore
// plans an update that publishes it.
func (r *automationResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	if req.State.Raw.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("has_unpublished_changes"), false)...)
		return
	}
	var unpublished types.Bool
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("has_unpublished_changes"), &unpublished)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.Plan.Raw.Equal(req.State.Raw) && !unpublished.ValueBool() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("has_unpublished_changes"), false)...)
	// A publish or a status change moves these, so they are known only after the apply.
	for _, name := range []string{"status", "paused_reason", "activated_at", "updated_at"} {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(name), types.StringUnknown())...)
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("published_version"), types.Int64Unknown())...)
}

func (r *automationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.Client, got %T.", req.ProviderData))
		return
	}
	r.client = c
}

func saveAutomationBaseline(ctx context.Context, private privateSetter, a *client.Automation) diag.Diagnostics {
	b, err := json.Marshal(a.AutomationDefinition)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Error saving the automation definition", err.Error())
		return diags
	}
	return private.SetKey(ctx, automationDefinitionKey, b)
}

func (r *automationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan automationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	wantActive := plan.Active.ValueBool()

	def, diags := automationDefinitionFromModel(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	a, err := r.client.CreateAutomation(ctx, client.AutomationFields{
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueStringPointer(),
		Definition:  def,
	})
	if err != nil {
		resp.Diagnostics.AddError("Error creating automation", automationError(err))
		return
	}

	// The automation exists now: record it as an unpublished draft before
	// anything else can fail, so it is never left unmanaged and the next
	// plan publishes and activates it again.
	resp.Diagnostics.Append(saveAutomationBaseline(ctx, resp.Private, a)...)
	setAutomationComputed(a, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(setPendingActive(ctx, resp.Private, &wantActive)...)
	a, ok := r.publishAndSetStatus(ctx, a, wantActive, &resp.Diagnostics)
	if ok {
		resp.Diagnostics.Append(setPendingActive(ctx, resp.Private, nil)...)
	}
	setAutomationComputed(a, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// publishAndSetStatus publishes the draft when it has unpublished changes,
// then activates or pauses the automation. It returns the latest automation
// it got, and false after an error, which it adds to diags.
func (r *automationResource) publishAndSetStatus(ctx context.Context, a *client.Automation, wantActive bool, diags *diag.Diagnostics) (*client.Automation, bool) {
	if a.HasUnpublishedChanges || a.Published == nil {
		published, err := r.client.PublishAutomation(ctx, a.ID)
		if err != nil {
			diags.AddError("Error publishing automation", automationError(err))
			return a, false
		}
		a = published
	}
	switch {
	case wantActive && a.Status != "active":
		active, err := r.client.ActivateAutomation(ctx, a.ID)
		if err != nil {
			diags.AddError("Error activating automation", automationError(err))
			return a, false
		}
		a = active
	case !wantActive && a.Status == "active":
		paused, err := r.client.PauseAutomation(ctx, a.ID)
		if err != nil {
			diags.AddError("Error pausing automation", automationError(err))
			return a, false
		}
		a = paused
	}
	return a, true
}

func (r *automationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state automationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	a, err := r.client.GetAutomation(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading automation", automationError(err))
		return
	}
	if a.Status == "archived" {
		// Read-only for good: the next plan creates a new one.
		resp.State.RemoveResource(ctx)
		return
	}

	baselineJSON, diags := req.Private.GetKey(ctx, automationDefinitionKey)
	resp.Diagnostics.Append(diags...)
	var baseline *client.AutomationDefinition
	if len(baselineJSON) > 0 {
		var b client.AutomationDefinition
		if json.Unmarshal(baselineJSON, &b) == nil {
			baseline = &b
		}
	}

	resp.Diagnostics.Append(setAutomationDefinition(ctx, a, baseline, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.Name = types.StringValue(a.Name)
	state.Description = types.StringPointerValue(a.Description)
	setAutomationComputed(a, &state)
	resp.Diagnostics.Append(saveAutomationBaseline(ctx, resp.Private, a)...)
	// A status an earlier apply could not reach, reached since (in the
	// dashboard, say), is no longer pending.
	if raw, d := req.Private.GetKey(ctx, automationPendingActiveKey); !d.HasError() && len(raw) > 0 {
		var want bool
		if json.Unmarshal(raw, &want) != nil || want == state.Active.ValueBool() {
			resp.Diagnostics.Append(setPendingActive(ctx, resp.Private, nil)...)
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *automationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state automationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	wantActive := plan.Active.ValueBool()

	definitionChanged := !plan.Steps.Equal(state.Steps) || !plan.Connections.Equal(state.Connections) || !plan.Settings.Equal(state.Settings)
	var a *client.Automation
	if definitionChanged || !plan.Name.Equal(state.Name) || !plan.Description.Equal(state.Description) {
		fields := client.AutomationFields{
			Name:        plan.Name.ValueString(),
			Description: plan.Description.ValueStringPointer(),
		}
		// The draft is written only when it changed: writing it marks it
		// unpublished, and a rename alone needs no new version.
		if definitionChanged {
			def, diags := automationDefinitionFromModel(ctx, &plan)
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
			fields.Definition = def
		}
		updated, err := r.client.UpdateAutomation(ctx, id, fields)
		if err != nil {
			resp.Diagnostics.AddError("Error updating automation", automationError(err))
			return
		}
		a = updated
		// Record the written draft before publishing, so a failed publish
		// leaves state that plans the publish again.
		resp.Diagnostics.Append(saveAutomationBaseline(ctx, resp.Private, a)...)
		setAutomationComputed(a, &plan)
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		if resp.Diagnostics.HasError() {
			return
		}
	} else {
		current, err := r.client.GetAutomation(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("Error reading automation", automationError(err))
			return
		}
		a = current
	}

	resp.Diagnostics.Append(setPendingActive(ctx, resp.Private, &wantActive)...)
	a, ok := r.publishAndSetStatus(ctx, a, wantActive, &resp.Diagnostics)
	if ok {
		resp.Diagnostics.Append(setPendingActive(ctx, resp.Private, nil)...)
	}
	setAutomationComputed(a, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *automationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state automationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()

	err := r.client.DeleteAutomation(ctx, id)
	if err == nil || client.IsNotFound(err) {
		return
	}
	if client.ErrorCode(err) != client.AutomationNotDeletableCode {
		resp.Diagnostics.AddError("Error deleting automation", automationError(err))
		return
	}

	// It has run: SMTPfast keeps it with its runs and numbers. Pause it if
	// needed, then archive it, which ends every live run.
	a, err := r.client.GetAutomation(ctx, id)
	if err != nil {
		if client.IsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Error reading automation", automationError(err))
		return
	}
	if a.Status == "active" {
		if _, err := r.client.PauseAutomation(ctx, id); err != nil {
			resp.Diagnostics.AddError("Error pausing automation", automationError(err))
			return
		}
	}
	if a.Status != "archived" {
		if _, err := r.client.ArchiveAutomation(ctx, id); err != nil {
			resp.Diagnostics.AddError("Error archiving automation", automationError(err))
			return
		}
	}
	resp.Diagnostics.AddWarning("Automation archived, not deleted",
		fmt.Sprintf("Automation %s has run, so SMTPfast cannot delete it outright. Terraform paused and archived it: its live runs exited, and it stays read-only with its runs and numbers. "+
			"Delete it in the dashboard to remove those too.", id))
}

func (r *automationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// setPendingActive records the active value an apply is working towards, or
// removes the record when want is nil.
func setPendingActive(ctx context.Context, private privateSetter, want *bool) diag.Diagnostics {
	if want == nil {
		return private.SetKey(ctx, automationPendingActiveKey, nil)
	}
	b, _ := json.Marshal(*want)
	return private.SetKey(ctx, automationPendingActiveKey, b)
}

// automationActiveModifier plans an omitted active as its current state
// value, or true on create, so a pause or start made in the dashboard is
// kept. After an apply that failed before it could activate or pause the
// automation, it plans what that apply wanted instead, so the next apply
// finishes the job.
type automationActiveModifier struct{}

func (automationActiveModifier) Description(context.Context) string {
	return "Keeps the current value when omitted; true on create."
}

func (m automationActiveModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (automationActiveModifier) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if !req.ConfigValue.IsNull() {
		return
	}
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		resp.PlanValue = types.BoolValue(true)
		return
	}
	resp.PlanValue = req.StateValue
	if req.Private == nil {
		return
	}
	raw, diags := req.Private.GetKey(ctx, automationPendingActiveKey)
	var want bool
	if !diags.HasError() && len(raw) > 0 && json.Unmarshal(raw, &want) == nil {
		resp.PlanValue = types.BoolValue(want)
	}
}

// automationError adds the problems the API found to its message, and
// explains a 404 from a team without automations.
func automationError(err error) string {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		return err.Error()
	}
	var b bytes.Buffer
	b.WriteString(err.Error())
	for _, issue := range apiErr.Issues {
		b.WriteString("\n  - ")
		if issue.Path != "" {
			b.WriteString(issue.Path + ": ")
		}
		b.WriteString(issue.Message)
	}
	switch {
	case apiErr.StatusCode == http.StatusNotFound:
		b.WriteString("\n\nAutomations answer 404 to teams that do not have them turned on.")
	case apiErr.Code == client.AutomationArchivedCode:
		b.WriteString("\n\nThe automation was archived outside Terraform. Run terraform plan again: Terraform plans a new one.")
	}
	return b.String()
}

// automationDefinitionFromModel builds the draft to send from the
// configuration.
func automationDefinitionFromModel(ctx context.Context, m *automationResourceModel) (*client.AutomationDefinition, diag.Diagnostics) {
	var diags diag.Diagnostics
	def := &client.AutomationDefinition{}

	var steps []automationStepModel
	diags.Append(m.Steps.ElementsAs(ctx, &steps, false)...)
	for _, s := range steps {
		cfg := json.RawMessage(`{}`)
		if !s.Config.IsNull() {
			cfg = json.RawMessage(s.Config.ValueString())
		}
		def.Steps = append(def.Steps, client.AutomationStep{Key: s.Key.ValueString(), Type: s.Type.ValueString(), Config: cfg})
	}

	if !m.Connections.IsNull() {
		var conns []automationConnectionModel
		diags.Append(m.Connections.ElementsAs(ctx, &conns, false)...)
		for _, c := range conns {
			def.Connections = append(def.Connections, client.AutomationConnection{From: c.From.ValueString(), To: c.To.ValueString(), Type: c.Type.ValueString()})
		}
	}

	if !m.Settings.IsNull() {
		def.Settings = json.RawMessage(m.Settings.ValueString())
	}
	return def, diags
}

// setAutomationDefinition copies the draft definition the API reports onto
// the model. Parts that match baseline, the definition the API returned last
// time, keep their configured text, since the API stores a normalised form.
// Parts that differ (changed outside Terraform, or everything after an
// import) are written as the API returns them, as compact JSON, so the next
// plan shows the change.
func setAutomationDefinition(ctx context.Context, a *client.Automation, baseline *client.AutomationDefinition, m *automationResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	var prior []automationStepModel
	if baseline != nil && !m.Steps.IsNull() && !m.Steps.IsUnknown() {
		diags.Append(m.Steps.ElementsAs(ctx, &prior, false)...)
	}
	keepPrior := baseline != nil && len(prior) == len(a.Steps) && len(baseline.Steps) == len(a.Steps)
	steps := make([]automationStepModel, 0, len(a.Steps))
	for i, s := range a.Steps {
		if keepPrior && sameAutomationStep(s, baseline.Steps[i]) {
			steps = append(steps, prior[i])
			continue
		}
		cfg, err := compactJSON(s.Config)
		if err != nil {
			diags.AddError("Error reading automation", fmt.Sprintf("step %q has a config that is not valid JSON: %v", s.Key, err))
			return diags
		}
		steps = append(steps, automationStepModel{Key: types.StringValue(s.Key), Type: types.StringValue(s.Type), Config: types.StringValue(cfg)})
	}
	list, d := types.ListValueFrom(ctx, automationStepObjectType, steps)
	diags.Append(d...)
	m.Steps = list

	if len(a.Connections) == 0 && (m.Connections.IsNull() || m.Connections.IsUnknown()) {
		m.Connections = types.ListNull(automationConnectionObjectType)
	} else {
		conns := make([]automationConnectionModel, 0, len(a.Connections))
		for _, c := range a.Connections {
			typ := c.Type
			if typ == "" {
				typ = "default"
			}
			conns = append(conns, automationConnectionModel{From: types.StringValue(c.From), To: types.StringValue(c.To), Type: types.StringValue(typ)})
		}
		list, d := types.ListValueFrom(ctx, automationConnectionObjectType, conns)
		diags.Append(d...)
		m.Connections = list
	}

	switch {
	case baseline != nil && jsonEqual(a.Settings, baseline.Settings) && !m.Settings.IsUnknown():
		// Unchanged since Terraform last saw it: keep the configured text.
	case m.Settings.IsNull() && isDefaultAutomationSettings(a.Settings):
		// Omitted in the configuration, and the API holds its defaults.
	default:
		settings, err := compactJSON(a.Settings)
		if err != nil {
			diags.AddError("Error reading automation", fmt.Sprintf("settings are not valid JSON: %v", err))
			return diags
		}
		m.Settings = types.StringValue(settings)
	}
	return diags
}

func sameAutomationStep(a, b client.AutomationStep) bool {
	return a.Key == b.Key && a.Type == b.Type && jsonEqual(a.Config, b.Config)
}

// setAutomationComputed copies the server-side fields onto the model, with
// active reporting whether the automation runs.
func setAutomationComputed(a *client.Automation, m *automationResourceModel) {
	m.ID = types.StringValue(a.ID)
	m.Active = types.BoolValue(a.Status == "active")
	m.Status = types.StringValue(a.Status)
	m.PausedReason = types.StringPointerValue(a.PausedReason)
	if a.Published != nil {
		m.PublishedVersion = types.Int64Value(a.Published.Version)
	} else {
		m.PublishedVersion = types.Int64Null()
	}
	m.HasUnpublishedChanges = types.BoolValue(a.HasUnpublishedChanges)
	m.ActivatedAt = types.StringPointerValue(a.ActivatedAt)
	m.CreatedAt = types.StringValue(a.CreatedAt)
	m.UpdatedAt = types.StringValue(a.UpdatedAt)
}

// isDefaultAutomationSettings reports whether settings are what the API
// stores when none are given.
func isDefaultAutomationSettings(raw json.RawMessage) bool {
	return len(raw) == 0 || jsonEqual(raw, json.RawMessage(`{"reentry":"once","goal":null,"exit_on_enter":null,"send_window":null}`))
}

func decodeJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("unexpected data after the JSON value")
	}
	return v, nil
}

// jsonEqual reports whether a and b hold the same JSON value, ignoring
// formatting and key order. An empty value equals null.
func jsonEqual(a, b []byte) bool {
	if len(bytes.TrimSpace(a)) == 0 {
		a = []byte("null")
	}
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte("null")
	}
	va, errA := decodeJSON(a)
	vb, errB := decodeJSON(b)
	return errA == nil && errB == nil && reflect.DeepEqual(va, vb)
}

// compactJSON writes raw the way Terraform's jsonencode does: compact, with
// object keys sorted.
func compactJSON(raw []byte) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "{}", nil
	}
	v, err := decodeJSON(raw)
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// jsonObject requires a JSON object, such as jsonencode() of an HCL object.
func jsonObject() validator.String {
	return stringFunc{
		desc: "must be a JSON object",
		fn: func(s string) string {
			v, err := decodeJSON([]byte(s))
			if err != nil {
				return "must be a JSON object, such as jsonencode({ ... }): " + err.Error()
			}
			if _, ok := v.(map[string]any); !ok {
				return "must be a JSON object, such as jsonencode({ ... })"
			}
			return ""
		},
	}
}
