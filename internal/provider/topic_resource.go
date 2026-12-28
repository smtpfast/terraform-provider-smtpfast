package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/smtpfast/terraform-provider-smtpfast/internal/client"
)

var (
	_ resource.Resource                   = &topicResource{}
	_ resource.ResourceWithConfigure      = &topicResource{}
	_ resource.ResourceWithImportState    = &topicResource{}
	_ resource.ResourceWithValidateConfig = &topicResource{}
)

var (
	topicSubscriptions = []string{"opt_in", "opt_out"}
	topicVisibilities  = []string{"public", "private"}
)

// NewTopicResource returns a new smtpfast_topic resource.
func NewTopicResource() resource.Resource {
	return &topicResource{}
}

type topicResource struct {
	client *client.Client
}

type topicResourceModel struct {
	ID                        types.String `tfsdk:"id"`
	Name                      types.String `tfsdk:"name"`
	Description               types.String `tfsdk:"description"`
	DefaultSubscription       types.String `tfsdk:"default_subscription"`
	Visibility                types.String `tfsdk:"visibility"`
	SubscribeExistingContacts types.Bool   `tfsdk:"subscribe_existing_contacts"`
	CreatedAt                 types.String `tfsdk:"created_at"`
}

func (r *topicResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_topic"
}

func (r *topicResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A subscription topic (Resend-compatible), such as product updates or a weekly digest. Contacts opt in to or out of each topic on their preference page, " +
			"and broadcasts and automation emails sent under a topic reach only the contacts subscribed to it. Terraform manages the topic itself, not who is subscribed.\n\n" +
			"Deleting a topic deletes every contact's choice about it. The API refuses while a signup form signs people up to the topic, a broadcast not yet sent uses it, " +
			"or an active or paused automation uses it.\n\n" +
			"Needs a provider API key with the `contact:read` and `contact:write` scopes.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Unique identifier of the topic. Broadcasts, signup forms and automations take it as a topic ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name of the topic, shown on the preference page, up to 50 characters. Updates in place.",
				Required:            true,
				Validators:          trimmedLine(50),
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "What the topic is about, shown on the preference page, up to 200 characters. Omit it for none.",
				Optional:            true,
				Validators:          []validator.String{jsLengthBetween(1, 200), trimmed()},
			},
			"default_subscription": schema.StringAttribute{
				MarkdownDescription: "The subscription of a contact who never chose: `opt_in` sends them the topic's emails until they opt out; `opt_out` sends them nothing until they opt in. " +
					"The API cannot change it, so changing it replaces the topic, which deletes every contact's choice about it.",
				Required:      true,
				Validators:    []validator.String{stringvalidator.OneOf(topicSubscriptions...)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"visibility": schema.StringAttribute{
				MarkdownDescription: "`public` shows the topic on every contact's preference page; `private` only on the page of contacts who are opted in. `private` when Terraform creates the topic; " +
					"when omitted afterwards, a change made in the dashboard is kept.",
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{stringvalidator.OneOf(topicVisibilities...)},
				PlanModifiers: []planmodifier.String{keepStateOrDefaultString{def: "private"}},
			},
			"subscribe_existing_contacts": schema.BoolAttribute{
				MarkdownDescription: "With `default_subscription = \"opt_out\"`, opt in every contact who is subscribed and not suppressed when Terraform creates the topic. " +
					"Used only on create: changing it later changes nothing in SMTPfast. Defaults to `false`.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{keepStateOrDefaultBool{def: false}},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "Creation timestamp (RFC 3339).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// ValidateConfig refuses subscribe_existing_contacts on an opt_in topic,
// which every contact already gets.
func (r *topicResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m topicResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if m.SubscribeExistingContacts.ValueBool() && !m.DefaultSubscription.IsUnknown() && m.DefaultSubscription.ValueString() != "opt_out" {
		resp.Diagnostics.AddAttributeError(path.Root("subscribe_existing_contacts"), "Invalid value",
			"subscribe_existing_contacts needs default_subscription = \"opt_out\": an opt_in topic already reaches every contact who has not opted out.")
	}
}

func (r *topicResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *topicResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan topicResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	topic, err := r.client.CreateTopic(ctx, client.TopicCreateRequest{
		Name:                      plan.Name.ValueString(),
		Description:               plan.Description.ValueStringPointer(),
		DefaultSubscription:       plan.DefaultSubscription.ValueString(),
		Visibility:                plan.Visibility.ValueString(),
		SubscribeExistingContacts: plan.SubscribeExistingContacts.ValueBool(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error creating topic", err.Error())
		return
	}

	mapTopicToState(topic, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *topicResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state topicResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	topic, err := r.client.GetTopic(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading topic", err.Error())
		return
	}

	mapTopicToState(topic, &state)
	// The API does not return it: keep what was applied (false after an import).
	if state.SubscribeExistingContacts.IsNull() || state.SubscribeExistingContacts.IsUnknown() {
		state.SubscribeExistingContacts = types.BoolValue(false)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *topicResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state topicResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A change to subscribe_existing_contacts alone has nothing to send.
	if plan.Name.Equal(state.Name) && plan.Description.Equal(state.Description) && plan.Visibility.Equal(state.Visibility) {
		plan.CreatedAt = state.CreatedAt
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		return
	}

	// The description is always sent, so removing it clears it.
	topic, err := r.client.UpdateTopic(ctx, state.ID.ValueString(), client.TopicUpdateRequest{
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueStringPointer(),
		Visibility:  plan.Visibility.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error updating topic", err.Error())
		return
	}

	mapTopicToState(topic, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *topicResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state topicResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.DeleteTopic(ctx, state.ID.ValueString()); err != nil {
		if client.IsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Error deleting topic", topicDeleteError(err))
	}
}

func (r *topicResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// topicDeleteError explains a refused delete: something still uses the topic.
func topicDeleteError(err error) string {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict {
		return "SMTPfast keeps a topic while a signup form signs people up to it, a broadcast not yet sent uses it, or an active or paused automation uses it. " +
			"Remove it from those first, then apply again.\n\n" + err.Error()
	}
	return err.Error()
}

func mapTopicToState(t *client.Topic, m *topicResourceModel) {
	m.ID = types.StringValue(t.ID)
	m.Name = types.StringValue(t.Name)
	m.Description = types.StringPointerValue(t.Description)
	m.DefaultSubscription = types.StringValue(t.DefaultSubscription)
	m.Visibility = types.StringValue(t.Visibility)
	m.CreatedAt = types.StringValue(t.CreatedAt)
}
