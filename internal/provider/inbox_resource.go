package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

var username = regexp.MustCompile(`^[a-z0-9._+-]+$`)

var (
	_ resource.Resource                = &inboxResource{}
	_ resource.ResourceWithConfigure   = &inboxResource{}
	_ resource.ResourceWithImportState = &inboxResource{}
	_ resource.ResourceWithModifyPlan  = &inboxResource{}
)

// A replaced inbox at the same address waits for the old one's deletion, which runs in the background: this long, and
// this often.
var (
	inboxDeletingWait     = 10 * time.Minute
	inboxDeletingInterval = 10 * time.Second
)

func NewInboxResource() resource.Resource { return &inboxResource{} }

type inboxResource struct {
	client *client.Client
}

type inboxModel struct {
	ID          types.String `tfsdk:"id"`
	InboxID     types.String `tfsdk:"inbox_id"`
	Email       types.String `tfsdk:"email"`
	Username    types.String `tfsdk:"username"`
	Domain      types.String `tfsdk:"domain"`
	PodID       types.String `tfsdk:"pod_id"`
	DisplayName types.String `tfsdk:"display_name"`
	ClientID    types.String `tfsdk:"client_id"`
	Deactivated types.Bool   `tfsdk:"deactivated"`
	Signature   types.Object `tfsdk:"signature"`
	Metadata    types.Map    `tfsdk:"metadata"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

var signatureAttrTypes = map[string]attr.Type{"text": types.StringType, "html": types.StringType}

func (r *inboxResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_inbox"
}

func (r *inboxResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepState := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	replaceWhenSet := []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An inbox with a fixed address, such as a support or billing inbox. Inboxes an application " +
			"creates at runtime, such as one per tenant, are better left to the application. A new `username` or " +
			"`domain` renames the inbox: it keeps its mail, and still receives mail at the old address. " +
			"`display_name`, `deactivated`, `signature` and `metadata` also change in place; `pod_id` and " +
			"`client_id` replace the inbox. Deleting an inbox deletes its mail.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Same as `inbox_id`.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
			"inbox_id": schema.StringAttribute{
				MarkdownDescription: "ID of the inbox: the email address it was created with, also after a rename. " +
					"Refer to the inbox by it in other resources, rather than by `email`.",
				Computed:      true,
				PlanModifiers: keepState,
			},
			"email": schema.StringAttribute{
				MarkdownDescription: "Email address of the inbox.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
			"username": schema.StringAttribute{
				MarkdownDescription: "The part of the address before `@`, in lower case. Generated when not set.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       keepState,
				Validators: []validator.String{
					stringvalidator.RegexMatches(username, "must be a username in lower case"),
				},
			},
			"domain": schema.StringAttribute{
				MarkdownDescription: "Domain of the address: a verified domain, or a subdomain of a verified domain " +
					"with subdomains enabled. `agentmail.to` when not set. An inbox moved to another domain keeps its " +
					"address on the old one, which can't be deleted while the inbox exists: add the new domain as its " +
					"own `agentmail_domain`.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: keepState,
				Validators: []validator.String{
					stringvalidator.RegexMatches(domainName, "must be a domain name in lower case"),
				},
			},
			"pod_id": schema.StringAttribute{
				MarkdownDescription: "Pod the inbox belongs to. The organization's default pod when not set.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       replaceWhenSet,
			},
			"display_name": schema.StringAttribute{
				MarkdownDescription: "Display name, as in `Display Name <username@domain>`. When not set, AgentMail's " +
					"default is kept and later changes outside Terraform are left alone.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: keepState,
			},
			"client_id": schema.StringAttribute{
				MarkdownDescription: "Caller-chosen unique name for the inbox, which makes its creation safe to retry. " +
					"Generated when not set. Changing it replaces the inbox.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: replaceWhenSet,
			},
			"deactivated": schema.BoolAttribute{
				MarkdownDescription: "Whether the inbox has stopped sending and receiving mail. Mail that arrives while " +
					"it is deactivated is neither delivered nor bounced, then or later. Defaults to `false`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"signature": schema.SingleNestedAttribute{
				MarkdownDescription: "Signature added to every message the inbox sends. Removing it from the " +
					"configuration removes it from the inbox.",
				Optional: true,
				Attributes: map[string]schema.Attribute{
					"text": schema.StringAttribute{
						MarkdownDescription: "Signature for the plain-text part, at most 1,000 characters.",
						Required:            true,
					},
					"html": schema.StringAttribute{
						MarkdownDescription: "Signature for the HTML part, at most 4,000 characters. When not set, the " +
							"HTML part gets `text` with its line breaks.",
						Optional: true,
					},
				},
			},
			"metadata": schema.MapAttribute{
				MarkdownDescription: "Custom key-value pairs, as strings. When not set, metadata the application " +
					"keeps on the inbox is left alone. When set, it is the inbox's whole metadata: other keys are " +
					"removed.",
				ElementType:   types.StringType,
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Map{mapplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the inbox was created.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
		},
	}
}

func (r *inboxResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// A new username or domain changes the address, so a plan with one must not promise the email in state.
func (r *inboxResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var state, plan inboxModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.Username.Equal(state.Username) || !plan.Domain.Equal(state.Domain) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("email"), types.StringUnknown())...)
	}
}

func (r *inboxResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan inboxModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	clientID := plan.ClientID.ValueString()
	if plan.ClientID.IsUnknown() || plan.ClientID.IsNull() {
		clientID = "terraform-" + uuid.NewString()
	}
	body := client.CreateInbox{
		Username:    plan.Username.ValueString(),
		Domain:      plan.Domain.ValueString(),
		DisplayName: plan.DisplayName.ValueString(),
		ClientID:    clientID,
		Signature:   signatureOf(ctx, plan.Signature, &resp.Diagnostics),
		Metadata:    metadataOf(ctx, plan.Metadata, &resp.Diagnostics),
	}
	if plan.Deactivated.ValueBool() {
		body.Status = "deactivated"
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// An inbox being deleted at the same address, the one a replacement just deleted, frees it once its deletion
	// finishes.
	deadline := time.Now().Add(inboxDeletingWait)
	inbox, err := r.client.CreateInbox(ctx, plan.PodID.ValueString(), body)
	for client.IsDeleting(err) && time.Now().Before(deadline) {
		if sleepErr := sleepContext(ctx, inboxDeletingInterval); sleepErr != nil {
			break
		}
		inbox, err = r.client.CreateInbox(ctx, plan.PodID.ValueString(), body)
	}
	if err != nil {
		resp.Diagnostics.AddError("Creating AgentMail inbox", err.Error())
		return
	}

	// A client_id that already names an inbox returns it as it is: bring it to the configuration.
	if update := inboxUpdate(ctx, inboxFromAPI(ctx, inbox, plan, &resp.Diagnostics), plan, &resp.Diagnostics); !update.Empty() {
		updated, err := r.client.UpdateInbox(ctx, inbox.InboxID, update)
		if err != nil {
			resp.Diagnostics.Append(resp.State.Set(ctx, inboxFromAPI(ctx, inbox, plan, &resp.Diagnostics))...)
			resp.Diagnostics.AddError("Updating new AgentMail inbox", err.Error())
			return
		}
		inbox = updated
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, inboxFromAPI(ctx, inbox, plan, &resp.Diagnostics))...)
}

func (r *inboxResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state inboxModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	inbox, err := r.client.GetInbox(ctx, state.ID.ValueString())
	if client.IsNotFound(err) || client.IsDeleting(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading AgentMail inbox", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, inboxFromAPI(ctx, inbox, state, &resp.Diagnostics))...)
}

func (r *inboxResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state, plan inboxModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	update := inboxUpdate(ctx, state, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	inbox, err := r.client.GetInbox(ctx, state.ID.ValueString())
	if err == nil && !update.Empty() {
		inbox, err = r.client.UpdateInbox(ctx, state.ID.ValueString(), update)
	}
	if err != nil {
		resp.Diagnostics.AddError("Updating AgentMail inbox", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, inboxFromAPI(ctx, inbox, plan, &resp.Diagnostics))...)
}

func (r *inboxResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state inboxModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteInbox(ctx, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Deleting AgentMail inbox", err.Error())
	}
}

// Imports by any of the inbox's addresses. Read then sets the ID.
func (r *inboxResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), strings.ToLower(req.ID))...)
}

func inboxFromAPI(ctx context.Context, inbox *client.Inbox, prior inboxModel, diags *diag.Diagnostics) inboxModel {
	username, domain, _ := strings.Cut(inbox.Email, "@")
	model := inboxModel{
		ID:          types.StringValue(inbox.InboxID),
		InboxID:     types.StringValue(inbox.InboxID),
		Email:       types.StringValue(inbox.Email),
		Username:    types.StringValue(strings.ToLower(username)),
		Domain:      types.StringValue(strings.ToLower(domain)),
		PodID:       types.StringValue(inbox.PodID),
		DisplayName: types.StringNull(),
		ClientID:    types.StringNull(),
		Deactivated: types.BoolValue(inbox.Deactivated()),
		Signature:   types.ObjectNull(signatureAttrTypes),
		CreatedAt:   types.StringValue(inbox.CreatedAt),
	}
	if inbox.DisplayName != "" {
		model.DisplayName = types.StringValue(inbox.DisplayName)
	}
	if inbox.ClientID != "" {
		model.ClientID = types.StringValue(inbox.ClientID)
	}
	if inbox.Signature != nil {
		html := types.StringNull()
		if inbox.Signature.HTML != "" {
			html = types.StringValue(inbox.Signature.HTML)
		}
		signature, d := types.ObjectValue(signatureAttrTypes, map[string]attr.Value{
			"text": types.StringValue(inbox.Signature.Text),
			"html": html,
		})
		diags.Append(d...)
		model.Signature = signature
	}
	metadata := map[string]string{}
	for key, value := range inbox.Metadata {
		metadata[key] = metadataString(value)
	}
	// No metadata reads as an empty map once the configuration manages it, and as null when it does not.
	if len(metadata) == 0 && prior.Metadata.IsNull() {
		model.Metadata = types.MapNull(types.StringType)
	} else {
		value, d := types.MapValueFrom(ctx, types.StringType, metadata)
		diags.Append(d...)
		model.Metadata = value
	}
	return model
}

// The update that brings an inbox from `current` to `desired`; empty when nothing differs.
func inboxUpdate(ctx context.Context, current, desired inboxModel, diags *diag.Diagnostics) client.UpdateInbox {
	var update client.UpdateInbox
	// The part of the address the configuration leaves out stays as it is.
	username, domain := desired.Username, desired.Domain
	if username.IsUnknown() {
		username = current.Username
	}
	if domain.IsUnknown() {
		domain = current.Domain
	}
	if !username.Equal(current.Username) || !domain.Equal(current.Domain) {
		email := username.ValueString() + "@" + domain.ValueString()
		update.Email = &email
	}
	if !desired.DisplayName.IsNull() && !desired.DisplayName.IsUnknown() && !desired.DisplayName.Equal(current.DisplayName) {
		value := desired.DisplayName.ValueString()
		update.DisplayName = &value
	}
	if !desired.Deactivated.IsUnknown() && current.Deactivated.ValueBool() != desired.Deactivated.ValueBool() {
		status := "active"
		if desired.Deactivated.ValueBool() {
			status = "deactivated"
		}
		update.Status = &status
	}
	if !desired.Signature.Equal(current.Signature) {
		signature := signatureOf(ctx, desired.Signature, diags)
		update.Signature = &signature
	}
	// Metadata the configuration sets is the inbox's whole metadata: changed keys are sent, and removed ones as null.
	if !desired.Metadata.IsNull() && !desired.Metadata.IsUnknown() && !desired.Metadata.Equal(current.Metadata) {
		want := map[string]string{}
		diags.Append(desired.Metadata.ElementsAs(ctx, &want, false)...)
		have := map[string]string{}
		if !current.Metadata.IsNull() && !current.Metadata.IsUnknown() {
			diags.Append(current.Metadata.ElementsAs(ctx, &have, false)...)
		}
		patch := map[string]any{}
		for key, value := range want {
			if held, ok := have[key]; !ok || held != value {
				patch[key] = value
			}
		}
		for key := range have {
			if _, ok := want[key]; !ok {
				patch[key] = nil
			}
		}
		if len(want) == 0 {
			var none map[string]any
			update.Metadata = &none
		} else if len(patch) > 0 {
			update.Metadata = &patch
		}
	}
	return update
}

func signatureOf(ctx context.Context, value types.Object, diags *diag.Diagnostics) *client.InboxSignature {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	var fields struct {
		Text types.String `tfsdk:"text"`
		HTML types.String `tfsdk:"html"`
	}
	diags.Append(value.As(ctx, &fields, basetypes.ObjectAsOptions{})...)
	return &client.InboxSignature{Text: fields.Text.ValueString(), HTML: fields.HTML.ValueString()}
}

func metadataOf(ctx context.Context, value types.Map, diags *diag.Diagnostics) map[string]any {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	values := map[string]string{}
	diags.Append(value.ElementsAs(ctx, &values, false)...)
	out := make(map[string]any, len(values))
	for key, v := range values {
		out[key] = v
	}
	return out
}

// A metadata value as a string: the API also stores numbers and booleans, which an application may have set.
func metadataString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return fmt.Sprint(v)
	}
}
