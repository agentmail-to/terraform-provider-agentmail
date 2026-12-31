// Package provider is the AgentMail Terraform provider.
package provider

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

const (
	apiKeyEnv  = "AGENTMAIL_API_KEY"
	baseURLEnv = "AGENTMAIL_BASE_URL"
)

var _ provider.Provider = &agentmailProvider{}

type agentmailProvider struct {
	version string
	// Set only by tests, to reach a local fake API over TLS it trusts.
	httpClient *http.Client
}

var httpsURL = regexp.MustCompile(`^https://[^\s/?#]+[^\s]*$`)

type providerModel struct {
	APIKey  types.String `tfsdk:"api_key"`
	BaseURL types.String `tfsdk:"base_url"`
}

// New returns the provider's constructor, for providerserver and the acceptance tests.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &agentmailProvider{version: version}
	}
}

func (p *agentmailProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "agentmail"
	resp.Version = p.version
}

func (p *agentmailProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage AgentMail organization configuration, such as webhooks and domains. " +
			"Each provider configuration manages one organization: configure one alias per organization.",
		Attributes: map[string]schema.Attribute{
			"api_key": schema.StringAttribute{
				MarkdownDescription: "API key of the organization to manage. Can also be set with the `" + apiKeyEnv +
					"` environment variable. The key needs only the permissions for the objects it manages.",
				Optional:  true,
				Sensitive: true,
			},
			"base_url": schema.StringAttribute{
				MarkdownDescription: "Base URL of the AgentMail API, `" + client.DefaultBaseURL + "` by default. " +
					"Use `https://api.agentmail.eu` for the EU. Can also be set with the `" + baseURLEnv +
					"` environment variable.",
				Optional: true,
			},
		},
	}
}

func (p *agentmailProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if config.APIKey.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Unknown AgentMail API key",
			"The API key must be known when the provider is configured. Set it from a value known at plan time, "+
				"or with the "+apiKeyEnv+" environment variable.")
	}
	if config.BaseURL.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("base_url"), "Unknown AgentMail base URL",
			"The base URL must be known when the provider is configured.")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	apiKey := os.Getenv(apiKeyEnv)
	if !config.APIKey.IsNull() {
		apiKey = config.APIKey.ValueString()
	}
	baseURL := os.Getenv(baseURLEnv)
	if !config.BaseURL.IsNull() {
		baseURL = config.BaseURL.ValueString()
	}

	if apiKey == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Missing AgentMail API key",
			"Set api_key in the provider configuration or the "+apiKeyEnv+" environment variable.")
	}
	if baseURL != "" {
		if parsed, err := url.Parse(baseURL); err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			resp.Diagnostics.AddAttributeError(path.Root("base_url"), "Invalid AgentMail base URL",
				"base_url must be an https URL, such as https://api.agentmail.eu.")
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	var options []client.Option
	if p.httpClient != nil {
		options = append(options, client.WithHTTPClient(p.httpClient))
	}
	c := client.New(baseURL, apiKey, "terraform-provider-agentmail/"+p.version, options...)
	resp.DataSourceData = c
	resp.ResourceData = c
}

func (p *agentmailProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{NewWebhookResource, NewDomainResource, NewDomainVerificationResource, NewInboxResource, NewAPIKeyResource, NewPodResource, NewMemberProfile, NewGroupProfile}
}

func (p *agentmailProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{NewPodDataSource, NewDomainDataSource, NewWebhooksDataSource, NewMemberDataSource, NewGroupDataSource}
}
