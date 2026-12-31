package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

type profileResource struct {
	client *client.Client
	kind   string
}

func NewMemberProfile() resource.Resource { return &profileResource{kind: "member"} }
func NewGroupProfile() resource.Resource  { return &profileResource{kind: "group"} }
func (r *profileResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.kind + "_access_profile"
}
func (r *profileResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client = req.ProviderData.(*client.Client)
	}
}

type profileModel struct {
	ID          types.String `tfsdk:"id"`
	ProfileID   types.String `tfsdk:"profile_id"`
	SubjectID   types.String `tfsdk:"subject_id"`
	ClientID    types.String `tfsdk:"client_id"`
	PodID       types.String `tfsdk:"pod_id"`
	InboxID     types.String `tfsdk:"inbox_id"`
	Name        types.String `tfsdk:"name"`
	Permissions types.Map    `tfsdk:"permissions"`
	Revision    types.String `tfsdk:"revision"`
}
type profile struct {
	ProfileID   string            `json:"profile_id"`
	Revision    string            `json:"revision"`
	ClientID    string            `json:"client_id"`
	Name        string            `json:"name"`
	Scope       map[string]string `json:"scope"`
	Permissions map[string]bool   `json:"permissions"`
}

func (r *profileResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{MarkdownDescription: "A direct " + r.kind + " profile. Import by subject_id/profile_id. Changing subject, client ID or scope replaces the grant. Revoke before removing its parent. Missing parents stop refresh to avoid treating a directory outage as revocation. Edits may invalidate dependent custom profiles and OAuth connections.", Attributes: map[string]schema.Attribute{
		"id":          schema.StringAttribute{Computed: true},
		"subject_id":  schema.StringAttribute{Required: true, PlanModifiers: replace, MarkdownDescription: "ID from the agentmail_" + r.kind + " data source."},
		"profile_id":  schema.StringAttribute{Computed: true},
		"revision":    schema.StringAttribute{Computed: true},
		"client_id":   schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()}, MarkdownDescription: "Unique per subject. Required to create, omit for legacy imports."},
		"name":        schema.StringAttribute{Required: true},
		"pod_id":      schema.StringAttribute{Optional: true, PlanModifiers: replace},
		"inbox_id":    schema.StringAttribute{Optional: true, PlanModifiers: replace},
		"permissions": schema.MapAttribute{Required: true, ElementType: types.BoolType, MarkdownDescription: "Explicit permission map. Omitted permissions are denied."},
	}}
}
func (r *profileResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{resourcevalidator.ExactlyOneOf(path.MatchRoot("pod_id"), path.MatchRoot("inbox_id"))}
}
func validSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\")
}
func (r *profileResource) collection(m profileModel) string {
	return "/" + r.kind + "s/" + url.PathEscape(m.SubjectID.ValueString()) + "/access-profiles"
}
func (r *profileResource) item(m profileModel) string {
	return r.collection(m) + "/" + url.PathEscape(m.ProfileID.ValueString())
}
func (m profileModel) scope() map[string]string {
	if !m.PodID.IsNull() {
		return map[string]string{"pod_id": m.PodID.ValueString()}
	}
	return map[string]string{"inbox_id": m.InboxID.ValueString()}
}
func (m *profileModel) set(ctx context.Context, p profile, diags *diag.Diagnostics) {
	if p.ProfileID == "" || p.Revision == "" || p.Permissions == nil || len(p.Scope) != 1 || (p.Scope["pod_id"] == "" && p.Scope["inbox_id"] == "") || (!m.ProfileID.IsUnknown() && !m.ProfileID.IsNull() && m.ProfileID.ValueString() != p.ProfileID) {
		diags.AddError("Invalid profile response", "Expected a direct grant with a stable ID, revision, scope and permissions.")
		return
	}
	m.ID = types.StringValue(m.SubjectID.ValueString() + "/" + p.ProfileID)
	m.ProfileID = types.StringValue(p.ProfileID)
	m.Revision = types.StringValue(p.Revision)
	m.Name = types.StringValue(p.Name)
	m.ClientID = optionalValue(p.ClientID)
	m.PodID = optionalValue(p.Scope["pod_id"])
	m.InboxID = optionalValue(p.Scope["inbox_id"])
	perms, d := types.MapValueFrom(ctx, types.BoolType, p.Permissions)
	diags.Append(d...)
	m.Permissions = perms
}
func optionalValue(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}
func (r *profileResource) write(ctx context.Context, m *profileModel, old *profileModel, d *diag.Diagnostics) {
	if !validSegment(m.SubjectID.ValueString()) {
		d.AddError("Invalid subject", "Expected a single subject ID.")
		return
	}
	var perms map[string]bool
	d.Append(m.Permissions.ElementsAs(ctx, &perms, false)...)
	if d.HasError() {
		return
	}
	body := map[string]any{"name": m.Name.ValueString(), "permissions": perms}
	req := client.Request{Method: http.MethodPost, Path: r.collection(*m), Body: body, Repeatable: true}
	if old == nil {
		if m.ClientID.ValueString() == "" {
			d.AddError("Missing client_id", "A unique client_id is required for creation.")
			return
		}
		body["client_id"] = m.ClientID.ValueString()
		body["scope"] = m.scope()
	} else {
		m.ProfileID = old.ProfileID
		req.Method = http.MethodPatch
		req.Path = r.item(*old)
		req.Headers = map[string]string{"If-Match": old.Revision.ValueString()}
		req.Repeatable = false
	}
	var p profile
	if err := r.client.Do(ctx, req, &p); err != nil {
		d.AddError("Writing access profile", err.Error())
		return
	}
	m.set(ctx, p, d)
}
func (r *profileResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m profileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if !resp.Diagnostics.HasError() {
		r.write(ctx, &m, nil, &resp.Diagnostics)
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}
func (r *profileResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, old profileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if !resp.Diagnostics.HasError() {
		r.write(ctx, &m, &old, &resp.Diagnostics)
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

// A missing directory or subject must not be interpreted as a deleted grant.
func profileGone(err error) bool {
	var api *client.Error
	return errors.As(err, &api) && api.StatusCode == http.StatusNotFound && api.Name == "AccessProfileNotFoundError"
}
func (r *profileResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m profileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var p profile
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: r.item(m)}, &p)
	if profileGone(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading access profile", err.Error())
		return
	}
	m.set(ctx, p, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}
func (r *profileResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m profileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: r.item(m), Headers: map[string]string{"If-Match": m.Revision.ValueString()}}, nil)
	if err != nil && !profileGone(err) {
		resp.Diagnostics.AddError("Revoking access profile", err.Error())
	}
}
func (r *profileResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || !validSegment(parts[0]) || !validSegment(parts[1]) {
		resp.Diagnostics.AddError("Invalid profile ID", fmt.Sprintf("Expected %s ID/profile ID.", r.kind))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("subject_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("profile_id"), parts[1])...)
}

// Terraform can plan the create half of a replacement separately. Refuse it before
// deleting an imported grant whose configuration has no create-time client ID.
func (r *profileResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var clientID types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("client_id"), &clientID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.State.Raw.IsNull() || len(resp.RequiresReplace) > 0 {
		if clientID.IsNull() || (!clientID.IsUnknown() && clientID.ValueString() == "") {
			resp.Diagnostics.AddError("Missing client_id", "Specify a client_id before creating or replacing this profile.")
		}
	}
}
