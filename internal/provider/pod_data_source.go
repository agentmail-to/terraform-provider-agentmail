package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

var (
	_ datasource.DataSource                     = &podDataSource{}
	_ datasource.DataSourceWithConfigure        = &podDataSource{}
	_ datasource.DataSourceWithConfigValidators = &podDataSource{}
)

func NewPodDataSource() datasource.DataSource { return &podDataSource{} }

type podDataSource struct {
	client *client.Client
}

type podDataModel struct {
	ID        types.String `tfsdk:"id"`
	PodID     types.String `tfsdk:"pod_id"`
	ClientID  types.String `tfsdk:"client_id"`
	Name      types.String `tfsdk:"name"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func (d *podDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pod"
}

func (d *podDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Looks up a pod by its `pod_id` or its `client_id`, such as the pod an application created " +
			"for a tenant with the tenant's ID as `client_id`. Set exactly one of them.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Same as `pod_id`.",
				Computed:            true,
			},
			"pod_id": schema.StringAttribute{
				MarkdownDescription: "ID of the pod.",
				Optional:            true,
				Computed:            true,
			},
			"client_id": schema.StringAttribute{
				MarkdownDescription: "Client ID the pod was created with.",
				Optional:            true,
				Computed:            true,
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name of the pod.",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the pod was created.",
				Computed:            true,
			},
		},
	}
}

func (d *podDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("pod_id"), path.MatchRoot("client_id")),
	}
}

func (d *podDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *podDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config podDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	byClientID := !config.ClientID.IsNull()
	id := config.PodID.ValueString()
	if byClientID {
		id = config.ClientID.ValueString()
	}
	pod, err := d.client.GetPod(ctx, id)
	// The API reads an identifier as a pod_id first, so a pod_id asked for by client_id, or the reverse, is a miss.
	if err == nil && ((byClientID && pod.ClientID != id) || (!byClientID && pod.PodID != id)) {
		err = fmt.Errorf("no pod with that %s", map[bool]string{true: "client_id", false: "pod_id"}[byClientID])
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading AgentMail pod", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, podModel(pod))...)
}

func podModel(pod *client.Pod) podDataModel {
	model := podDataModel{
		ID:        types.StringValue(pod.PodID),
		PodID:     types.StringValue(pod.PodID),
		ClientID:  types.StringNull(),
		Name:      types.StringValue(pod.Name),
		CreatedAt: types.StringValue(pod.CreatedAt),
	}
	if pod.ClientID != "" {
		model.ClientID = types.StringValue(pod.ClientID)
	}
	return model
}
