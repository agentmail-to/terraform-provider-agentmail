package provider

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

var (
	_ resource.Resource                = &webhookResource{}
	_ resource.ResourceWithConfigure   = &webhookResource{}
	_ resource.ResourceWithImportState = &webhookResource{}
	_ resource.ResourceWithModifyPlan  = &webhookResource{}
)

func NewWebhookResource() resource.Resource { return &webhookResource{} }

type webhookResource struct {
	client *client.Client
}

type webhookModel struct {
	ID                        types.String `tfsdk:"id"`
	WebhookID                 types.String `tfsdk:"webhook_id"`
	URL                       types.String `tfsdk:"url"`
	EventTypes                types.Set    `tfsdk:"event_types"`
	Enabled                   types.Bool   `tfsdk:"enabled"`
	Description               types.String `tfsdk:"description"`
	PodIDs                    types.Set    `tfsdk:"pod_ids"`
	InboxIDs                  types.Set    `tfsdk:"inbox_ids"`
	ClientID                  types.String `tfsdk:"client_id"`
	RotateSecretTrigger       types.String `tfsdk:"rotate_secret_trigger"`
	SecretRotationGracePeriod types.Int64  `tfsdk:"secret_rotation_grace_period_seconds"`
	Secret                    types.String `tfsdk:"secret"`
	CreatedAt                 types.String `tfsdk:"created_at"`
	UpdatedAt                 types.String `tfsdk:"updated_at"`
}

func (r *webhookResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_webhook"
}

func (r *webhookResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepState := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An organization webhook: an HTTPS endpoint AgentMail delivers events to. Changing `url`, " +
			"`event_types`, `enabled`, `description`, `pod_ids` or `inbox_ids` updates the webhook in place, keeping " +
			"its ID and signing secret. With neither `pod_ids` nor `inbox_ids`, it receives events from every pod and " +
			"inbox in the organization, including ones created later.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Same as `webhook_id`.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
			"webhook_id": schema.StringAttribute{
				MarkdownDescription: "ID of the webhook.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
			"url": schema.StringAttribute{
				MarkdownDescription: "HTTPS URL to deliver events to.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(httpsURL, "must be an https URL")},
			},
			"event_types": schema.SetAttribute{
				MarkdownDescription: "Event types to deliver, such as `message.received`. Not checked against a fixed " +
					"list: the API refuses an unknown one. Opt-in types need permissions on the provider's key, such as " +
					"`label_spam_read` for `message.received.spam`.",
				ElementType: types.StringType,
				Required:    true,
				Validators:  []validator.Set{setvalidator.SizeAtLeast(1)},
			},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether AgentMail delivers to the webhook. AgentMail disables a webhook whose " +
					"deliveries have failed for 5 days; the next apply turns it back on. Defaults to `true`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Description of the webhook, up to 256 characters.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 256)},
			},
			"pod_ids": schema.SetAttribute{
				MarkdownDescription: "Pods to receive events from. With `inbox_ids`, at most 10 combined.",
				ElementType:         types.StringType,
				Optional:            true,
				Validators:          []validator.Set{setvalidator.SizeAtLeast(1)},
			},
			"inbox_ids": schema.SetAttribute{
				MarkdownDescription: "Inboxes to receive events from, by `inbox_id`. With `pod_ids`, at most 10 combined.",
				ElementType:         types.StringType,
				Optional:            true,
				Validators:          []validator.Set{setvalidator.SizeAtLeast(1)},
			},
			"client_id": schema.StringAttribute{
				MarkdownDescription: "Caller-chosen unique name for the webhook, which makes its creation safe to " +
					"retry. Generated when not set. A create with the `client_id` of an existing webhook adopts that " +
					"webhook and updates it to this configuration. Changing it creates a new webhook.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplace(),
				},
			},
			"rotate_secret_trigger": schema.StringAttribute{
				MarkdownDescription: "Change this to any new value to rotate the signing secret. The previous secret " +
					"also signs deliveries for `secret_rotation_grace_period_seconds`, so the receiving application can " +
					"switch to the new one without dropping deliveries.",
				Optional: true,
			},
			"secret_rotation_grace_period_seconds": schema.Int64Attribute{
				MarkdownDescription: "How long, in seconds, the previous secret also signs deliveries after a " +
					"rotation, from 0 to 604800 (7 days). Defaults to the API's 86400 (24 hours).",
				Optional:   true,
				Validators: []validator.Int64{int64validator.Between(0, 604800)},
			},
			"secret": schema.StringAttribute{
				MarkdownDescription: "Signing secret, to verify deliveries.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers:       keepState,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the webhook was created.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "When the webhook was last updated.",
				Computed:            true,
			},
		},
	}
}

func (r *webhookResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// A rotation replaces the secret, so a plan that rotates must not promise the one in state.
func (r *webhookResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var state, plan webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if rotates(state, plan) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("secret"), types.StringUnknown())...)
	}
}

func (r *webhookResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	clientID := plan.ClientID.ValueString()
	if plan.ClientID.IsUnknown() || plan.ClientID.IsNull() {
		clientID = "terraform-" + uuid.NewString()
	}
	body := client.CreateWebhook{
		URL:         plan.URL.ValueString(),
		EventTypes:  stringsOf(ctx, plan.EventTypes, &resp.Diagnostics),
		ClientID:    clientID,
		Description: plan.Description.ValueString(),
		PodIDs:      stringsOf(ctx, plan.PodIDs, &resp.Diagnostics),
		InboxIDs:    stringsOf(ctx, plan.InboxIDs, &resp.Diagnostics),
	}
	if resp.Diagnostics.HasError() {
		return
	}
	webhook, err := r.client.CreateWebhook(ctx, body)
	if err != nil {
		resp.Diagnostics.AddError("Creating AgentMail webhook", err.Error())
		return
	}

	// The create sets no on/off switch, and a client_id that already names a webhook returns that webhook as it is:
	// both are brought to the configuration with an update.
	current := webhookFromAPI(ctx, webhook, plan, &resp.Diagnostics)
	update := webhookUpdate(ctx, current, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !update.Empty() {
		updated, err := r.client.UpdateWebhook(ctx, webhook.WebhookID, update)
		if err != nil {
			// The webhook exists: keep it in state so the next apply updates it rather than create another.
			resp.Diagnostics.Append(resp.State.Set(ctx, webhookFromAPI(ctx, webhook, plan, &resp.Diagnostics))...)
			resp.Diagnostics.AddError("Updating new AgentMail webhook", err.Error())
			return
		}
		webhook = keepSecret(updated, webhook)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, webhookFromAPI(ctx, webhook, plan, &resp.Diagnostics))...)
}

func (r *webhookResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	webhook, err := r.client.GetWebhook(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading AgentMail webhook", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, webhookFromAPI(ctx, webhook, state, &resp.Diagnostics))...)
}

func (r *webhookResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state, plan webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()

	update := webhookUpdate(ctx, state, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var webhook *client.Webhook
	if !update.Empty() {
		updated, err := r.client.UpdateWebhook(ctx, id, update)
		if err != nil {
			resp.Diagnostics.AddError("Updating AgentMail webhook", err.Error())
			return
		}
		webhook = updated
	}

	if rotates(state, plan) {
		var grace *int64
		if !plan.SecretRotationGracePeriod.IsNull() {
			seconds := plan.SecretRotationGracePeriod.ValueInt64()
			grace = &seconds
		}
		// The key names this rotation, so a retry returns its secret rather than rotating again.
		rotated, err := r.client.RotateWebhookSecret(ctx, id, grace, "terraform-"+id+"-"+plan.RotateSecretTrigger.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Rotating AgentMail webhook secret", err.Error())
			if webhook != nil {
				resp.Diagnostics.Append(resp.State.Set(ctx, webhookFromAPI(ctx, webhook, state, &resp.Diagnostics))...)
			}
			return
		}
		// Read back: the API finishes the rotation's bookkeeping after it answers, so updated_at in the answer is
		// already stale. The read returns the new secret.
		webhook = rotated
		if read, err := r.client.GetWebhook(ctx, id); err == nil {
			webhook = keepSecret(read, rotated)
		}
	}

	if webhook == nil {
		// Only the provider-side arguments changed (the trigger cleared, or the grace period).
		read, err := r.client.GetWebhook(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("Reading AgentMail webhook", err.Error())
			return
		}
		webhook = read
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, webhookFromAPI(ctx, webhook, plan, &resp.Diagnostics))...)
}

func (r *webhookResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteWebhook(ctx, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Deleting AgentMail webhook", err.Error())
	}
}

// Imports by webhook_id (ep_...) or client_id: the API resolves either.
func (r *webhookResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	webhook, err := r.client.GetWebhook(ctx, req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Importing AgentMail webhook", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), webhook.WebhookID)...)
}

// The secret rotates when rotate_secret_trigger is set to a new value. Clearing it rotates nothing.
func rotates(state, plan webhookModel) bool {
	return !plan.RotateSecretTrigger.IsNull() && !plan.RotateSecretTrigger.Equal(state.RotateSecretTrigger)
}

// The API's webhook as state. `prior` is the plan or state it is read against: arguments only the provider holds come
// from it, and where the API's value means the same as prior's (a URL as the API normalizes it, an inbox address in
// another case) prior's spelling is kept, so a plan never shows a change that is not one.
func webhookFromAPI(ctx context.Context, webhook *client.Webhook, prior webhookModel, diags *diag.Diagnostics) webhookModel {
	model := webhookModel{
		ID:                        types.StringValue(webhook.WebhookID),
		WebhookID:                 types.StringValue(webhook.WebhookID),
		URL:                       types.StringValue(webhook.URL),
		Enabled:                   types.BoolValue(webhook.Enabled),
		Description:               types.StringNull(),
		ClientID:                  types.StringNull(),
		RotateSecretTrigger:       prior.RotateSecretTrigger,
		SecretRotationGracePeriod: prior.SecretRotationGracePeriod,
		Secret:                    prior.Secret,
		CreatedAt:                 types.StringValue(webhook.CreatedAt),
		UpdatedAt:                 types.StringValue(webhook.UpdatedAt),
	}
	if !prior.URL.IsNull() && !prior.URL.IsUnknown() && sameURL(prior.URL.ValueString(), webhook.URL) {
		model.URL = prior.URL
	}
	if webhook.Description != "" {
		model.Description = types.StringValue(webhook.Description)
	}
	if webhook.ClientID != "" {
		model.ClientID = types.StringValue(webhook.ClientID)
	}
	if webhook.Secret != "" {
		model.Secret = types.StringValue(webhook.Secret)
	}
	if model.Secret.IsUnknown() {
		model.Secret = types.StringNull()
	}
	model.EventTypes = setOf(ctx, webhook.EventTypes, prior.EventTypes, false, diags)
	model.PodIDs = setOf(ctx, webhook.PodIDs, prior.PodIDs, false, diags)
	model.InboxIDs = setOf(ctx, webhook.InboxIDs, prior.InboxIDs, true, diags)
	return model
}

// The update that brings a webhook from `current` to `desired`; empty when nothing differs.
func webhookUpdate(ctx context.Context, current, desired webhookModel, diags *diag.Diagnostics) client.UpdateWebhook {
	var update client.UpdateWebhook
	if !sameURL(current.URL.ValueString(), desired.URL.ValueString()) {
		value := desired.URL.ValueString()
		update.URL = &value
	}
	if !current.Description.Equal(desired.Description) {
		var value *string
		if !desired.Description.IsNull() {
			text := desired.Description.ValueString()
			value = &text
		}
		update.Description = &value
	}
	if !current.EventTypes.Equal(desired.EventTypes) {
		update.EventTypes = stringsOf(ctx, desired.EventTypes, diags)
	}
	if !current.Enabled.Equal(desired.Enabled) && !desired.Enabled.IsUnknown() {
		value := desired.Enabled.ValueBool()
		update.Enabled = &value
	}
	update.AddPodIDs, update.RemovePodIDs = setChanges(ctx, current.PodIDs, desired.PodIDs, false, diags)
	update.AddInboxIDs, update.RemoveInboxIDs = setChanges(ctx, current.InboxIDs, desired.InboxIDs, true, diags)
	return update
}

// keepSecret carries the create's secret onto a later answer, should that answer leave it out.
func keepSecret(updated, created *client.Webhook) *client.Webhook {
	if updated.Secret == "" {
		updated.Secret = created.Secret
	}
	return updated
}

func stringsOf(ctx context.Context, set types.Set, diags *diag.Diagnostics) []string {
	if set.IsNull() || set.IsUnknown() {
		return nil
	}
	var values []string
	diags.Append(set.ElementsAs(ctx, &values, false)...)
	slices.Sort(values)
	return values
}

// A set from the API's list: null when empty, as the schema refuses an empty set. An element prior holds in another
// case keeps prior's spelling when foldCase is set.
func setOf(ctx context.Context, values []string, prior types.Set, foldCase bool, diags *diag.Diagnostics) types.Set {
	if len(values) == 0 {
		return types.SetNull(types.StringType)
	}
	spelled := slices.Clone(values)
	if foldCase {
		for i, value := range spelled {
			for _, held := range stringsOf(ctx, prior, diags) {
				if strings.EqualFold(held, value) {
					spelled[i] = held
				}
			}
		}
	}
	set, d := types.SetValueFrom(ctx, types.StringType, spelled)
	diags.Append(d...)
	return set
}

// What to add and remove to go from one set to another, compared without case when foldCase is set.
func setChanges(ctx context.Context, current, desired types.Set, foldCase bool, diags *diag.Diagnostics) (add, remove []string) {
	have, want := stringsOf(ctx, current, diags), stringsOf(ctx, desired, diags)
	contains := func(list []string, value string) bool {
		return slices.ContainsFunc(list, func(item string) bool {
			if foldCase {
				return strings.EqualFold(item, value)
			}
			return item == value
		})
	}
	for _, value := range want {
		if !contains(have, value) {
			add = append(add, value)
		}
	}
	for _, value := range have {
		if !contains(want, value) {
			remove = append(remove, value)
		}
	}
	return add, remove
}

// Whether two URLs name the same endpoint once normalized as the API normalizes them: scheme and host in lower case,
// and an empty path as "/".
func sameURL(a, b string) bool {
	if a == b {
		return true
	}
	parsedA, errA := url.Parse(a)
	parsedB, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	normalize := func(u *url.URL) string {
		u.Scheme = strings.ToLower(u.Scheme)
		u.Host = strings.ToLower(u.Host)
		if u.Path == "" {
			u.Path = "/"
		}
		return u.String()
	}
	return normalize(parsedA) == normalize(parsedB)
}
