package provider

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

var (
	_ resource.Resource                   = &apiKeyResource{}
	_ resource.ResourceWithConfigure      = &apiKeyResource{}
	_ resource.ResourceWithImportState    = &apiKeyResource{}
	_ resource.ResourceWithValidateConfig = &apiKeyResource{}
)

func NewAPIKeyResource() resource.Resource { return &apiKeyResource{} }

type apiKeyResource struct {
	client *client.Client
}

type apiKeyModel struct {
	ID          types.String `tfsdk:"id"`
	APIKeyID    types.String `tfsdk:"api_key_id"`
	Name        types.String `tfsdk:"name"`
	PodID       types.String `tfsdk:"pod_id"`
	InboxID     types.String `tfsdk:"inbox_id"`
	Permissions types.Set    `tfsdk:"permissions"`
	ExpiresAt   types.String `tfsdk:"expires_at"`
	ClientID    types.String `tfsdk:"client_id"`
	APIKey      types.String `tfsdk:"api_key"`
	Prefix      types.String `tfsdk:"prefix"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func (r *apiKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_key"
}

func (r *apiKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepState := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	replaces := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A bearer API key, such as the key an application uses. `name` and `permissions` change in " +
			"place, keeping the secret; `pod_id`, `inbox_id`, `expires_at` and `client_id` create a new key. The secret " +
			"(`api_key`) is known only to the apply that creates the key: store it from there, for example in a " +
			"secrets manager.\n\nA key can only create keys with permissions it holds itself, so the provider's key " +
			"needs every permission it grants.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Same as `api_key_id`.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
			"api_key_id": schema.StringAttribute{
				MarkdownDescription: "ID of the key.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name of the key, up to 256 characters.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 256)},
			},
			"pod_id": schema.StringAttribute{
				MarkdownDescription: "Pod to scope the key to: it can then reach only that pod's resources.",
				Optional:            true,
				PlanModifiers:       replaces,
			},
			"inbox_id": schema.StringAttribute{
				MarkdownDescription: "Inbox to scope the key to, by email address: it can then reach only that inbox.",
				Optional:            true,
				PlanModifiers:       replaces,
			},
			"permissions": schema.SetAttribute{
				MarkdownDescription: "Permissions the key holds, such as `inbox_read` or `message_send`; the API " +
					"reference lists them all. Not checked against a fixed list: the API refuses an unknown one. When " +
					"not set, the key gets the provider's key's permissions, and a provider key with none set (an " +
					"unrestricted key) creates an unrestricted key: set it to grant only what the key needs. A change takes up to " +
					"5 minutes to reach requests made with the key, since AgentMail caches a key's permissions: a " +
					"permission removed here can still be used until then.",
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Validators:  []validator.Set{setvalidator.SizeAtLeast(1)},
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
				},
			},
			"expires_at": schema.StringAttribute{
				MarkdownDescription: "When the key stops working, as an RFC 3339 time in the future. Without it, the " +
					"key does not expire, unless the provider's key does: a key never outlives the key that created it. " +
					"Changing it to another time creates a new key.",
				Optional: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(
					func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
						resp.RequiresReplace = !sameInstant(req.StateValue, req.PlanValue)
					},
					"Changing expires_at to another time creates a new key.",
					"Changing `expires_at` to another time creates a new key.",
				)},
			},
			"client_id": schema.StringAttribute{
				MarkdownDescription: "Caller-chosen name for the key, unique in the organization: get, update and " +
					"delete accept it in place of `api_key_id`. Generated when not set. A create with a `client_id` " +
					"already in use fails rather than return that key, since its secret cannot be given again; if " +
					"that key is one a failed apply left behind, delete it and apply again. Changing it creates a new key.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplace(),
				},
			},
			"api_key": schema.StringAttribute{
				MarkdownDescription: "The secret, known only to the apply that creates the key. An imported key has none.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers:       keepState,
			},
			"prefix": schema.StringAttribute{
				MarkdownDescription: "First characters of the secret, to recognize the key by.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the key was created.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
		},
	}
}

func (r *apiKeyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config apiKeyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !config.PodID.IsNull() && !config.InboxID.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("inbox_id"), "Conflicting scope",
			"Set pod_id or inbox_id, not both: an inbox key is scoped to its inbox's pod already.")
	}
	if !config.ExpiresAt.IsNull() && !config.ExpiresAt.IsUnknown() {
		if _, err := time.Parse(time.RFC3339, config.ExpiresAt.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("expires_at"), "Invalid expires_at",
				"expires_at must be an RFC 3339 time, such as 2027-01-01T00:00:00Z.")
		}
	}
}

func (r *apiKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *apiKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan apiKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	clientID := plan.ClientID.ValueString()
	if plan.ClientID.IsUnknown() || plan.ClientID.IsNull() {
		clientID = "terraform-" + uuid.NewString()
	}
	var permissions map[string]bool
	if granted := stringsOf(ctx, plan.Permissions, &resp.Diagnostics); granted != nil {
		permissions = map[string]bool{}
		for _, name := range granted {
			permissions[name] = true
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.client.CreateAPIKey(ctx, plan.PodID.ValueString(), plan.InboxID.ValueString(), client.CreateAPIKey{
		Name:        plan.Name.ValueString(),
		ClientID:    clientID,
		Permissions: permissions,
		ExpiresAt:   plan.ExpiresAt.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Creating AgentMail API key", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, apiKeyFromAPI(ctx, key, plan, &resp.Diagnostics))...)
}

func (r *apiKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state apiKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.client.GetAPIKey(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading AgentMail API key", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, apiKeyFromAPI(ctx, key, state, &resp.Diagnostics))...)
}

func (r *apiKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state, plan apiKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var update client.UpdateAPIKey
	if !plan.Name.Equal(state.Name) {
		name := plan.Name.ValueString()
		update.Name = &name
	}
	// The API merges a permission map into the key's grants: send each one added as true and each one dropped as false.
	if !plan.Permissions.IsUnknown() && !plan.Permissions.IsNull() && !plan.Permissions.Equal(state.Permissions) {
		want := stringsOf(ctx, plan.Permissions, &resp.Diagnostics)
		have := stringsOf(ctx, state.Permissions, &resp.Diagnostics)
		update.Permissions = map[string]bool{}
		for _, name := range want {
			if !slices.Contains(have, name) {
				update.Permissions[name] = true
			}
		}
		for _, name := range have {
			if !slices.Contains(want, name) {
				update.Permissions[name] = false
			}
		}
		// An unrestricted key in state (no grants) becomes exactly the planned ones.
		if state.Permissions.IsNull() {
			for _, name := range want {
				update.Permissions[name] = true
			}
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.client.GetAPIKey(ctx, state.ID.ValueString())
	if err == nil && (update.Name != nil || update.Permissions != nil) {
		key, err = r.client.UpdateAPIKey(ctx, state.ID.ValueString(), update)
	}
	if err != nil {
		resp.Diagnostics.AddError("Updating AgentMail API key", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, apiKeyFromAPI(ctx, key, plan, &resp.Diagnostics))...)
}

func (r *apiKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state apiKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteAPIKey(ctx, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Deleting AgentMail API key", err.Error())
	}
}

// Imports by api_key_id or client_id. An imported key has no secret.
func (r *apiKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	key, err := r.client.GetAPIKey(ctx, req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Importing AgentMail API key", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), key.APIKeyID)...)
}

// The API's key as state. The secret and arguments the API echoes in another form come from prior: the secret, known
// to create only, and expires_at as configured when it names the same instant the API returns.
func apiKeyFromAPI(ctx context.Context, key *client.APIKey, prior apiKeyModel, diags *diag.Diagnostics) apiKeyModel {
	model := apiKeyModel{
		ID:        types.StringValue(key.APIKeyID),
		APIKeyID:  types.StringValue(key.APIKeyID),
		Name:      types.StringValue(key.Name),
		PodID:     prior.PodID,
		InboxID:   prior.InboxID,
		ExpiresAt: types.StringNull(),
		ClientID:  types.StringNull(),
		APIKey:    prior.APIKey,
		Prefix:    types.StringValue(key.Prefix),
		CreatedAt: types.StringValue(key.CreatedAt),
	}
	if key.APIKey != "" {
		model.APIKey = types.StringValue(key.APIKey)
	}
	if model.APIKey.IsUnknown() {
		model.APIKey = types.StringNull()
	}
	// The scope as configured, and the API's where nothing is (an import). An inbox key also carries its inbox's pod,
	// which is not its own scope: its pod_id stays as configured.
	known := func(v types.String) bool { return !v.IsNull() && !v.IsUnknown() }
	if !known(prior.InboxID) {
		model.InboxID = optionalString(key.InboxID)
	}
	switch {
	case known(model.InboxID):
		model.PodID = types.StringNull()
		if known(prior.PodID) {
			model.PodID = prior.PodID
		}
	case !known(prior.PodID):
		model.PodID = optionalString(key.PodID)
	}
	if key.ClientID != "" {
		model.ClientID = types.StringValue(key.ClientID)
	}
	// expires_at as configured when it names the API's instant. Otherwise (an import) the API's, in plain RFC 3339
	// rather than its milliseconds, so the usual way of writing it imports with no change.
	if key.ExpiresAt != "" {
		model.ExpiresAt = types.StringValue(key.ExpiresAt)
		if returned, err := time.Parse(time.RFC3339, key.ExpiresAt); err == nil {
			model.ExpiresAt = types.StringValue(returned.UTC().Format(time.RFC3339))
		}
		if sameInstant(prior.ExpiresAt, model.ExpiresAt) {
			model.ExpiresAt = prior.ExpiresAt
		}
	}
	granted := key.Granted()
	if granted == nil {
		model.Permissions = types.SetNull(types.StringType)
	} else {
		value, d := types.SetValueFrom(ctx, types.StringType, granted)
		diags.Append(d...)
		model.Permissions = value
	}
	return model
}

func optionalString(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

// Whether two RFC 3339 times name the same instant, however each is written. Null and unknown match only themselves.
func sameInstant(a, b types.String) bool {
	if a.IsNull() || a.IsUnknown() || b.IsNull() || b.IsUnknown() {
		return a.Equal(b)
	}
	ta, errA := time.Parse(time.RFC3339, a.ValueString())
	tb, errB := time.Parse(time.RFC3339, b.ValueString())
	if errA != nil || errB != nil {
		return a.Equal(b)
	}
	return ta.Equal(tb)
}
