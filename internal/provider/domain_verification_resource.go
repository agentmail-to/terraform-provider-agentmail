package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

var (
	_ resource.Resource              = &domainVerificationResource{}
	_ resource.ResourceWithConfigure = &domainVerificationResource{}
)

// How often a verification checks the domain's status, and how often it asks AgentMail to verify again in case DNS
// changed since the last ask.
var (
	verificationPollInterval  = 15 * time.Second
	verificationRetryInterval = 5 * time.Minute
)

const defaultVerificationTimeout = 45 * time.Minute

func NewDomainVerificationResource() resource.Resource { return &domainVerificationResource{} }

type domainVerificationResource struct {
	client *client.Client
}

type domainVerificationModel struct {
	ID       types.String   `tfsdk:"id"`
	DomainID types.String   `tfsdk:"domain_id"`
	Status   types.String   `tfsdk:"status"`
	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

func (r *domainVerificationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain_verification"
}

func (r *domainVerificationResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Waits until a domain is verified, after its DNS records are published. It creates " +
			"nothing in AgentMail: it asks AgentMail to verify the domain and checks its status until it is " +
			"`VERIFIED`, or fails when `timeouts.create` passes. Make it depend on the DNS records, so it starts " +
			"after they exist. Deleting it changes nothing.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Same as `domain_id`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"domain_id": schema.StringAttribute{
				MarkdownDescription: "ID of the domain to verify: `agentmail_domain`'s `domain_id`.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "The domain's verification status, `VERIFIED` once created.",
				Computed:            true,
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{
				Create:            true,
				CreateDescription: "How long to wait for the domain to verify: `45m` by default. DNS changes can take a while to propagate.",
			}),
		},
	}
}

func (r *domainVerificationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *domainVerificationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan domainVerificationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := plan.Timeouts.Create(ctx, defaultVerificationTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := plan.DomainID.ValueString()

	domain, err := r.waitForVerified(ctx, id, timeout)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("domain_id"), "Verifying AgentMail domain", err.Error())
		return
	}
	plan.ID = types.StringValue(domain.DomainID)
	plan.Status = types.StringValue(domain.Status)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Asks AgentMail to verify the domain, unless it already is, and checks its status until it is VERIFIED. It asks
// again every verificationRetryInterval: a record published after an ask is checked on the next one.
func (r *domainVerificationResource) waitForVerified(ctx context.Context, id string, timeout time.Duration) (*client.Domain, error) {
	deadline := time.Now().Add(timeout)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	domain, err := r.client.GetDomain(ctx, id)
	if err != nil {
		return nil, err
	}
	// The deadline can pass during a request as well as between them: either way, the answer is the timeout's.
	failed := func(err error) error {
		if ctx.Err() != nil {
			err = fmt.Errorf("not verified within %s", timeout)
		}
		return notVerified(domain, err)
	}
	var lastAsk time.Time
	for domain.Status != "VERIFIED" {
		if lastAsk.IsZero() || time.Since(lastAsk) >= verificationRetryInterval {
			if err := r.client.VerifyDomain(ctx, id); err != nil {
				return nil, failed(err)
			}
			lastAsk = time.Now()
		}
		if err := sleepContext(ctx, verificationPollInterval); err != nil {
			return nil, failed(err)
		}
		next, err := r.client.GetDomain(ctx, id)
		if err != nil {
			return nil, failed(err)
		}
		domain = next
	}
	return domain, nil
}

// The error for a domain that has not verified, with what still stands in its way: the status, the API's reason,
// and each record not yet found as expected.
func notVerified(domain *client.Domain, cause error) error {
	message := fmt.Sprintf("domain %s is %s", domain.Domain, domain.Status)
	if domain.Reason != "" {
		message += " (" + domain.Reason + ")"
	}
	var pending []string
	for _, record := range domain.Records {
		if record.Status != "" && record.Status != "VALID" {
			pending = append(pending, fmt.Sprintf("%s %s: %s", record.Type, record.Name, record.Status))
		}
	}
	slices.Sort(pending)
	if len(pending) > 0 {
		message += "\nRecords not yet valid:\n  " + strings.Join(pending, "\n  ")
	}
	return fmt.Errorf("%w: %s", cause, message)
}

func (r *domainVerificationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state domainVerificationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	domain, err := r.client.GetDomain(ctx, state.DomainID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading AgentMail domain", err.Error())
		return
	}
	// A domain that stops verifying later keeps this resource: status shows it, and nothing is planned again.
	state.Status = types.StringValue(domain.Status)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Only timeouts can change without replacing the resource, and they matter only on create.
func (r *domainVerificationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan domainVerificationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	var state domainVerificationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Status = state.Status
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *domainVerificationResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}
