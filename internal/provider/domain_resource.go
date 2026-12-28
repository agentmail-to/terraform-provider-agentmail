package provider

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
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
	_ resource.Resource                = &domainResource{}
	_ resource.ResourceWithConfigure   = &domainResource{}
	_ resource.ResourceWithImportState = &domainResource{}
	_ resource.ResourceWithModifyPlan  = &domainResource{}
)

// The API's own domain format, lower case only: the API lowercases a name, and a config spelled otherwise would show
// a change on every plan.
var domainName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// How long a domain read waits for the domain's records when the API's DNS check is slow to answer with them.
var recordsWait = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}

func NewDomainResource() resource.Resource { return &domainResource{} }

type domainResource struct {
	client *client.Client
	sleep  func(context.Context, time.Duration) error
}

type domainModel struct {
	ID                types.String `tfsdk:"id"`
	DomainID          types.String `tfsdk:"domain_id"`
	Domain            types.String `tfsdk:"domain"`
	PodID             types.String `tfsdk:"pod_id"`
	FeedbackEnabled   types.Bool   `tfsdk:"feedback_enabled"`
	InboundEnabled    types.Bool   `tfsdk:"inbound_enabled"`
	SubdomainsEnabled types.Bool   `tfsdk:"subdomains_enabled"`
	ClientID          types.String `tfsdk:"client_id"`
	Status            types.String `tfsdk:"status"`
	Records           types.Map    `tfsdk:"records"`
	CreatedAt         types.String `tfsdk:"created_at"`
}

func (r *domainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (r *domainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepState := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A custom domain for sending and receiving email. Publish its `records` in the domain's DNS, " +
			"then use `agentmail_domain_verification` to wait until it is verified. `feedback_enabled`, " +
			"`inbound_enabled` and `subdomains_enabled` change in place; `domain` and `pod_id` replace it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Same as `domain_id`.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
			"domain_id": schema.StringAttribute{
				MarkdownDescription: "ID of the domain.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
			"domain": schema.StringAttribute{
				MarkdownDescription: "The domain name, in lower case, such as `mail.example.com`.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(domainName, "must be a domain name in lower case"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"pod_id": schema.StringAttribute{
				MarkdownDescription: "Pod the domain belongs to. Without it, the domain belongs to the organization and " +
					"every pod can use it.",
				Optional:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"feedback_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether bounce and complaint notifications are sent to the domain's inboxes. " +
					"Defaults to `true`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
			"inbound_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the domain receives email. Defaults to `true`. With `false`, the domain is " +
					"send-only and its existing email provider keeps receiving its mail; no inbound MX record is needed.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
			"subdomains_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether inboxes can use any subdomain of the domain. Adds a wildcard MX record. " +
					"Defaults to `false`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"client_id": schema.StringAttribute{
				MarkdownDescription: "Caller-chosen unique name for the domain, which makes its creation safe to retry. " +
					"Generated when not set. Changing it replaces the domain.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplace(),
				},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Verification status: `NOT_STARTED`, `PENDING`, `INVALID`, `FAILED`, `VERIFYING` or " +
					"`VERIFIED`.",
				Computed: true,
			},
			"records": schema.MapNestedAttribute{
				MarkdownDescription: "The DNS records to publish, keyed by what each is for: `dkim`, `feedback_mx`, " +
					"`spf` and `dmarc` always, `inbound_mx` unless `inbound_enabled` is false, and `subdomain_mx` when " +
					"`subdomains_enabled` is true. The keys are known before the domain is created, so a `for_each` " +
					"over them works in the same apply. A domain from before AgentMail signed DKIM itself has " +
					"`dkim_1` to `dkim_3` instead of `dkim`.",
				Computed: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"type": schema.StringAttribute{Computed: true, MarkdownDescription: "`TXT`, `MX` or `CNAME`."},
						"name": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "Name relative to the registrable domain, `@` for the registrable domain itself.",
						},
						"fqdn": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "Fully qualified name, without a trailing dot.",
						},
						"value": schema.StringAttribute{Computed: true, MarkdownDescription: "Value of the record."},
						"priority": schema.Int64Attribute{
							Computed:            true,
							MarkdownDescription: "Priority of an MX record; null for other types.",
						},
					},
				},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the domain was created.",
				Computed:            true,
				PlanModifiers:       keepState,
			},
		},
	}
}

func (r *domainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.Client, got %T.", req.ProviderData))
		return
	}
	r.client = c
	if r.sleep == nil {
		r.sleep = sleepContext
	}
}

// Plans the records' keys from the settings, so they are known before apply.
func (r *domainResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.InboundEnabled.IsUnknown() || plan.SubdomainsEnabled.IsUnknown() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("records"), types.MapUnknown(recordObjectType))...)
		return
	}
	inbound, subdomains := plan.InboundEnabled.ValueBool(), plan.SubdomainsEnabled.ValueBool()

	var state domainModel
	creating := req.State.Raw.IsNull()
	if !creating {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	// A replacement is a new domain, with a new DKIM key.
	replacing := !creating && (!plan.Domain.Equal(state.Domain) || !plan.PodID.Equal(state.PodID) ||
		(!plan.ClientID.IsUnknown() && !plan.ClientID.Equal(state.ClientID)))

	var records types.Map
	switch {
	case creating || replacing:
		records = plannedRecords(ctx, plannedRecordKeys(inbound, subdomains), types.MapNull(recordObjectType), &resp.Diagnostics)
	case state.InboundEnabled.Equal(plan.InboundEnabled) && state.SubdomainsEnabled.Equal(plan.SubdomainsEnabled):
		records = state.Records
	default:
		records = plannedRecords(ctx, updatedRecordKeys(state.Records, inbound, subdomains), state.Records, &resp.Diagnostics)
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("records"), records)...)
}

func (r *domainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	clientID := plan.ClientID.ValueString()
	if plan.ClientID.IsUnknown() || plan.ClientID.IsNull() {
		clientID = "terraform-" + uuid.NewString()
	}
	created, err := r.client.CreateDomain(ctx, plan.PodID.ValueString(), client.CreateDomain{
		Domain:            plan.Domain.ValueString(),
		ClientID:          clientID,
		FeedbackEnabled:   plan.FeedbackEnabled.ValueBoolPointer(),
		InboundEnabled:    plan.InboundEnabled.ValueBoolPointer(),
		SubdomainsEnabled: plan.SubdomainsEnabled.ValueBoolPointer(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Creating AgentMail domain", err.Error())
		return
	}

	// A client_id that already names a domain returns it as it is: bring it to the configuration.
	if update := domainUpdate(created, plan); !update.Empty() {
		if _, err := r.client.UpdateDomain(ctx, created.DomainID, update); err != nil {
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), created.DomainID)...)
			resp.Diagnostics.AddError("Updating new AgentMail domain", err.Error())
			return
		}
	}
	r.readIntoState(ctx, created.DomainID, plan, &resp.State, &resp.Diagnostics)
}

func (r *domainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	domain, err := getDomainWithRecords(ctx, r.client, r.sleep, state.ID.ValueString(), state.Records.Elements())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading AgentMail domain", err.Error())
		return
	}
	model := domainFromAPI(domain, state, &resp.Diagnostics)
	// The API leaves records out when its live DNS check times out: keep the last ones rather than show them gone.
	if len(domain.Records) == 0 {
		model.Records = state.Records
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
}

func (r *domainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state, plan domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current := &client.Domain{
		FeedbackEnabled:   state.FeedbackEnabled.ValueBool(),
		InboundEnabled:    state.InboundEnabled.ValueBoolPointer(),
		SubdomainsEnabled: state.SubdomainsEnabled.ValueBool(),
	}
	if update := domainUpdate(current, plan); !update.Empty() {
		if _, err := r.client.UpdateDomain(ctx, state.ID.ValueString(), update); err != nil {
			resp.Diagnostics.AddError("Updating AgentMail domain", err.Error())
			return
		}
	}
	r.readIntoState(ctx, state.ID.ValueString(), plan, &resp.State, &resp.Diagnostics)
}

func (r *domainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteDomain(ctx, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Deleting AgentMail domain", err.Error())
	}
}

// Imports by domain name, which is the domain's ID.
func (r *domainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// Reads the domain with its records, waiting a little for them when the API's DNS check is slow, and sets state.
func (r *domainResource) readIntoState(ctx context.Context, id string, plan domainModel, state stateSetter, diags *diag.Diagnostics) {
	domain, err := getDomainWithRecords(ctx, r.client, r.sleep, id, nil)
	if err != nil {
		diags.Append(state.SetAttribute(ctx, path.Root("id"), id)...)
		diags.AddError("Reading AgentMail domain", err.Error())
		return
	}
	diags.Append(state.Set(ctx, domainFromAPI(domain, plan, diags))...)
}

// Only refresh may reuse a previous map, and only for an omitted list
// when the previous records still cover the domain's current settings.
// Never stitch together records from different responses.
func getDomainWithRecords(ctx context.Context, c *client.Client, sleep func(context.Context, time.Duration) error, id string, prior map[string]attr.Value) (*client.Domain, error) {
	for attempt := 0; ; attempt++ {
		domain, err := c.GetDomain(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(domain.Records) == 0 && missingRecord(domain, prior) == "" {
			return domain, nil
		}
		keyed := recordsByKey(domain.Domain, domain.Records)
		missing := missingRecord(domain, keyed)
		if missing == "" && len(keyed) == len(domain.Records) {
			return domain, nil
		}
		if attempt == len(recordsWait) {
			if len(domain.Records) == 0 {
				return nil, fmt.Errorf("AgentMail returned domain %s without its DNS records; run again", id)
			}
			if missing != "" {
				return nil, fmt.Errorf("AgentMail returned incomplete DNS records for %s (missing %s); run again", id, missing)
			}
			return nil, fmt.Errorf("AgentMail returned conflicting DNS records for %s; run again", id)
		}
		if err := sleep(ctx, recordsWait[attempt]); err != nil {
			return nil, err
		}
	}
}

type stateSetter interface {
	Set(context.Context, any) diag.Diagnostics
	SetAttribute(context.Context, path.Path, any) diag.Diagnostics
}

func domainFromAPI(domain *client.Domain, _ domainModel, diags *diag.Diagnostics) domainModel {
	model := domainModel{
		ID:                types.StringValue(domain.DomainID),
		DomainID:          types.StringValue(domain.DomainID),
		Domain:            types.StringValue(domain.Domain),
		PodID:             types.StringNull(),
		FeedbackEnabled:   types.BoolValue(domain.FeedbackEnabled),
		InboundEnabled:    types.BoolValue(domain.ReceivesMail()),
		SubdomainsEnabled: types.BoolValue(domain.SubdomainsEnabled),
		ClientID:          types.StringNull(),
		Status:            types.StringValue(domain.Status),
		Records:           recordsValue(domain.Domain, domain.Records, diags),
		CreatedAt:         types.StringValue(domain.CreatedAt),
	}
	if domain.PodID != "" {
		model.PodID = types.StringValue(domain.PodID)
	}
	if domain.ClientID != "" {
		model.ClientID = types.StringValue(domain.ClientID)
	}
	return model
}

// The update that brings a domain's settings to the plan; empty when they already match.
func domainUpdate(current *client.Domain, plan domainModel) client.UpdateDomain {
	var update client.UpdateDomain
	if want := plan.FeedbackEnabled.ValueBool(); current.FeedbackEnabled != want {
		update.FeedbackEnabled = &want
	}
	if want := plan.InboundEnabled.ValueBool(); current.ReceivesMail() != want {
		update.InboundEnabled = &want
	}
	if want := plan.SubdomainsEnabled.ValueBool(); current.SubdomainsEnabled != want {
		update.SubdomainsEnabled = &want
	}
	return update
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
