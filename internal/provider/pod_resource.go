package provider

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

type podResource struct{ client *client.Client }

func NewPodResource() resource.Resource { return &podResource{} }
func (r *podResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pod"
}
func (r *podResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "An AgentMail pod. Creation requires a unique client_id for safe retries. Omit it when importing a pod without one. Name and client_id are immutable. Import existing pods by pod_id. An existing pod with the same client_id and name is adopted. Only empty pods can be deleted.", Attributes: map[string]schema.Attribute{
		"id":         schema.StringAttribute{Computed: true},
		"pod_id":     schema.StringAttribute{Computed: true},
		"name":       schema.StringAttribute{Required: true, MarkdownDescription: "Immutable display name."},
		"client_id":  schema.StringAttribute{Optional: true, Computed: true},
		"created_at": schema.StringAttribute{Computed: true},
	}}
}
func (r *podResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client = req.ProviderData.(*client.Client)
	}
}
func (r *podResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, old podDataModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if req.State.Raw.IsNull() {
		var input types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("client_id"), &input)...)
		if input.IsNull() {
			resp.Diagnostics.AddError("Missing client_id", "Specify a unique client_id when creating a pod.")
		}
		return
	}
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if (!plan.Name.IsUnknown() && !plan.Name.Equal(old.Name)) || (!plan.ClientID.IsUnknown() && !plan.ClientID.Equal(old.ClientID)) {
		resp.Diagnostics.AddError("Immutable pod", "Changing a pod name or client_id is unsupported. Keep the original values.")
	}
}
func (r *podResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan podDataModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, name := plan.ClientID.ValueString(), plan.Name.ValueString()
	if id == "" || name != strings.TrimSpace(name) {
		resp.Diagnostics.AddError("Invalid pod", "Provide a client_id and a trimmed name.")
		return
	}
	var pod client.Pod
	err := r.client.Do(ctx, client.Request{Method: http.MethodPost, Path: "/pods", Body: map[string]string{"client_id": id, "name": name}, Repeatable: true}, &pod)
	if err != nil {
		resp.Diagnostics.AddError("Creating pod", err.Error())
		return
	}
	if pod.ClientID != id || pod.Name != name || uuid.Validate(pod.PodID) != nil {
		resp.Diagnostics.AddError("Unexpected pod", "Check for an existing pod using the same client_id.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, podModel(&pod))...)
}
func (r *podResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var id string
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if uuid.Validate(id) != nil {
		resp.Diagnostics.AddError("Invalid pod ID", "Use the pod UUID for import.")
		return
	}
	pod, err := r.client.GetPod(ctx, id)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading pod", err.Error())
		return
	}
	if pod.PodID != id {
		resp.Diagnostics.AddError("Unexpected pod", "Expected a pod_id, received a client_id match.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, podModel(pod))...)
}
func (r *podResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Immutable pod", "Pod names and client IDs cannot be changed.")
}
func (r *podResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: "/pods/" + url.PathEscape(id.ValueString())}, nil)
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting pod", err.Error())
	}
}
func (r *podResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
