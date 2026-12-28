package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

var (
	_ datasource.DataSource              = &domainDataSource{}
	_ datasource.DataSourceWithConfigure = &domainDataSource{}
)

func NewDomainDataSource() datasource.DataSource { return &domainDataSource{} }

type domainDataSource struct {
	client *client.Client
}

func (d *domainDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (d *domainDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: description, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Looks up a domain by name, with its DNS records: for publishing the records of a domain " +
			"that another configuration, or the console, manages. The same attributes as the `agentmail_domain` resource.",
		Attributes: map[string]schema.Attribute{
			"domain": schema.StringAttribute{
				MarkdownDescription: "The domain name, in lower case.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(domainName, "must be a domain name in lower case"),
				},
			},
			"id":         computed("Same as `domain_id`."),
			"domain_id":  computed("ID of the domain."),
			"pod_id":     computed("Pod the domain belongs to; null for an organization domain."),
			"client_id":  computed("Client ID the domain was created with."),
			"status":     computed("Verification status: `NOT_STARTED`, `PENDING`, `INVALID`, `FAILED`, `VERIFYING` or `VERIFIED`."),
			"created_at": computed("When the domain was created."),
			"feedback_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether bounce and complaint notifications are sent to the domain's inboxes.",
				Computed:            true,
			},
			"inbound_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the domain receives email.",
				Computed:            true,
			},
			"subdomains_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether inboxes can use any subdomain of the domain.",
				Computed:            true,
			},
			"records": schema.MapNestedAttribute{
				MarkdownDescription: "The DNS records to publish, keyed as on the `agentmail_domain` resource.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"type":     computed("`TXT`, `MX` or `CNAME`."),
						"name":     computed("Name relative to the registrable domain, `@` for the registrable domain itself."),
						"fqdn":     computed("Fully qualified name, without a trailing dot."),
						"value":    computed("Value of the record."),
						"priority": schema.Int64Attribute{MarkdownDescription: "Priority of an MX record; null for other types.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *domainDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *domainDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config domainModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	domain, err := getDomainWithRecords(ctx, d.client, sleepContext, config.Domain.ValueString(), nil)
	if err != nil {
		resp.Diagnostics.AddError("Reading AgentMail domain", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, domainFromAPI(domain, config, &resp.Diagnostics))...)
}
