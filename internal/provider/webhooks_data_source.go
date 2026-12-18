package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

var (
	_ datasource.DataSource              = &webhooksDataSource{}
	_ datasource.DataSourceWithConfigure = &webhooksDataSource{}
)

func NewWebhooksDataSource() datasource.DataSource { return &webhooksDataSource{} }

type webhooksDataSource struct {
	client *client.Client
}

type webhooksDataModel struct {
	ID       types.String `tfsdk:"id"`
	URL      types.String `tfsdk:"url"`
	Webhooks types.List   `tfsdk:"webhooks"`
}

var listedWebhookAttrTypes = map[string]attr.Type{
	"webhook_id":  types.StringType,
	"client_id":   types.StringType,
	"url":         types.StringType,
	"description": types.StringType,
	"event_types": types.ListType{ElemType: types.StringType},
	"pod_ids":     types.ListType{ElemType: types.StringType},
	"inbox_ids":   types.ListType{ElemType: types.StringType},
	"enabled":     types.BoolType,
	"created_at":  types.StringType,
	"updated_at":  types.StringType,
}

func (d *webhooksDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_webhooks"
}

func (d *webhooksDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: description, Computed: true}
	}
	strings := func(description string) schema.ListAttribute {
		return schema.ListAttribute{MarkdownDescription: description, Computed: true, ElementType: types.StringType}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the organization's webhooks, newest first, to find stray or disabled endpoints. " +
			"Signing secrets are not listed: read one with the `agentmail_webhook` resource.",
		Attributes: map[string]schema.Attribute{
			"id": computed("Always `webhooks`."),
			"url": schema.StringAttribute{
				MarkdownDescription: "Only webhooks delivering to this URL, compared as the API normalizes URLs.",
				Optional:            true,
			},
			"webhooks": schema.ListNestedAttribute{
				MarkdownDescription: "The webhooks.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"webhook_id":  computed("ID of the webhook."),
						"client_id":   computed("Client ID of the webhook."),
						"url":         computed("URL it delivers to."),
						"description": computed("Description of the webhook."),
						"event_types": strings("Event types it delivers."),
						"pod_ids":     strings("Pods it receives events from; empty for every pod."),
						"inbox_ids":   strings("Inboxes it receives events from."),
						"enabled": schema.BoolAttribute{
							MarkdownDescription: "Whether it is enabled. AgentMail disables a webhook whose deliveries have failed for 5 days.",
							Computed:            true,
						},
						"created_at": computed("When it was created."),
						"updated_at": computed("When it was last updated."),
					},
				},
			},
		},
	}
}

func (d *webhooksDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *webhooksDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config webhooksDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	webhooks, err := d.client.ListWebhooks(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Listing AgentMail webhooks", err.Error())
		return
	}
	list := func(values []string) types.List {
		if values == nil {
			values = []string{}
		}
		value, diags := types.ListValueFrom(ctx, types.StringType, values)
		resp.Diagnostics.Append(diags...)
		return value
	}
	elements := []attr.Value{}
	for _, webhook := range webhooks {
		if !config.URL.IsNull() && !sameURL(config.URL.ValueString(), webhook.URL) {
			continue
		}
		object, diags := types.ObjectValue(listedWebhookAttrTypes, map[string]attr.Value{
			"webhook_id":  types.StringValue(webhook.WebhookID),
			"client_id":   optionalString(webhook.ClientID),
			"url":         types.StringValue(webhook.URL),
			"description": optionalString(webhook.Description),
			"event_types": list(webhook.EventTypes),
			"pod_ids":     list(webhook.PodIDs),
			"inbox_ids":   list(webhook.InboxIDs),
			"enabled":     types.BoolValue(webhook.Enabled),
			"created_at":  types.StringValue(webhook.CreatedAt),
			"updated_at":  types.StringValue(webhook.UpdatedAt),
		})
		resp.Diagnostics.Append(diags...)
		elements = append(elements, object)
	}
	value, diags := types.ListValue(types.ObjectType{AttrTypes: listedWebhookAttrTypes}, elements)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, webhooksDataModel{
		ID: types.StringValue("webhooks"), URL: config.URL, Webhooks: value,
	})...)
}
