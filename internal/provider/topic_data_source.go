package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/smtpfast/terraform-provider-smtpfast/internal/client"
)

var (
	_ datasource.DataSource                     = &topicDataSource{}
	_ datasource.DataSourceWithConfigure        = &topicDataSource{}
	_ datasource.DataSourceWithConfigValidators = &topicDataSource{}
)

// NewTopicDataSource returns a new smtpfast_topic data source.
func NewTopicDataSource() datasource.DataSource {
	return &topicDataSource{}
}

type topicDataSource struct {
	client *client.Client
}

type topicDataSourceModel struct {
	ID                  types.String `tfsdk:"id"`
	Name                types.String `tfsdk:"name"`
	Description         types.String `tfsdk:"description"`
	DefaultSubscription types.String `tfsdk:"default_subscription"`
	Visibility          types.String `tfsdk:"visibility"`
	CreatedAt           types.String `tfsdk:"created_at"`
}

func (d *topicDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_topic"
}

func (d *topicDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Look up an existing topic by its name or ID, for example one created in the dashboard, to pass its ID to an automation or your application. " +
			"Needs a provider API key with the `contact:read` scope.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Unique identifier of the topic. Set exactly one of `id` and `name`.",
				Optional:            true,
				Computed:            true,
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The topic's name, matched exactly (case matters). Set exactly one of `id` and `name`.",
				Optional:            true,
				Computed:            true,
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "What the topic is about, or null.",
				Computed:            true,
			},
			"default_subscription": schema.StringAttribute{
				MarkdownDescription: "`opt_in` or `opt_out`: the subscription of a contact who never chose.",
				Computed:            true,
			},
			"visibility": schema.StringAttribute{
				MarkdownDescription: "`public` or `private`.",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "Creation timestamp (RFC 3339).",
				Computed:            true,
			},
		},
	}
}

func (d *topicDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name")),
	}
}

func (d *topicDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.Client, got %T.", req.ProviderData))
		return
	}
	d.client = c
}

func (d *topicDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state topicDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var topic *client.Topic
	if !state.ID.IsNull() {
		found, err := d.client.GetTopic(ctx, state.ID.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Error reading topic", err.Error())
			return
		}
		topic = found
	} else {
		topics, err := d.client.ListTopics(ctx)
		if err != nil {
			resp.Diagnostics.AddError("Error listing topics", err.Error())
			return
		}
		for i := range topics {
			if topics[i].Name == state.Name.ValueString() {
				topic = &topics[i]
				break
			}
		}
		if topic == nil {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Topic not found", fmt.Sprintf("No topic named %q on this team.", state.Name.ValueString()))
			return
		}
	}

	state.ID = types.StringValue(topic.ID)
	state.Name = types.StringValue(topic.Name)
	state.Description = types.StringPointerValue(topic.Description)
	state.DefaultSubscription = types.StringValue(topic.DefaultSubscription)
	state.Visibility = types.StringValue(topic.Visibility)
	state.CreatedAt = types.StringValue(topic.CreatedAt)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}
