package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

type directoryLookup struct {
	client *client.Client
	kind   string
}

func NewMemberDataSource() datasource.DataSource { return &directoryLookup{kind: "member"} }
func NewGroupDataSource() datasource.DataSource  { return &directoryLookup{kind: "group"} }

func (d *directoryLookup) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.kind
}
func (d *directoryLookup) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData != nil {
		d.client = req.ProviderData.(*client.Client)
	}
}
func (d *directoryLookup) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"id":   schema.StringAttribute{Computed: true, MarkdownDescription: "Stable subject ID for an access profile."},
		"role": schema.StringAttribute{Computed: true, MarkdownDescription: "Effective member role or mapped group role, if any."},
	}
	if d.kind == "member" {
		attrs["email"] = schema.StringAttribute{Required: true, MarkdownDescription: "Verified login email."}
		attrs["restricted"] = schema.BoolAttribute{Computed: true}
	} else {
		attrs["name"] = schema.StringAttribute{Required: true}
		attrs["directory_id"] = schema.StringAttribute{Required: true}
	}
	resp.Schema = schema.Schema{MarkdownDescription: "Resolve exactly one organization " + d.kind + ".", Attributes: attrs}
}

type directoryEntry struct {
	MemberID    string `json:"member_id"`
	GroupID     string `json:"group_id"`
	DirectoryID string `json:"directory_id"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	Restricted  bool   `json:"restricted"`
}

func (d *directoryLookup) lookup(ctx context.Context, q url.Values) (directoryEntry, error) {
	var matches []directoryEntry
	seen := map[string]bool{}
	for {
		var page struct {
			Members []directoryEntry `json:"members"`
			Groups  []directoryEntry `json:"groups"`
			Next    string           `json:"next_page_token"`
		}
		if err := d.client.Do(ctx, client.Request{Method: http.MethodGet, Path: "/" + d.kind + "s?" + q.Encode()}, &page); err != nil {
			return directoryEntry{}, err
		}
		if d.kind == "member" {
			matches = append(matches, page.Members...)
		} else {
			matches = append(matches, page.Groups...)
		}
		if page.Next == "" || len(matches) > 1 {
			break
		}
		if seen[page.Next] {
			return directoryEntry{}, fmt.Errorf("repeated page token")
		}
		seen[page.Next] = true
		q.Set("page_token", page.Next)
	}
	if len(matches) != 1 {
		return directoryEntry{}, fmt.Errorf("expected exactly one matching %s, found %d", d.kind, len(matches))
	}
	return matches[0], nil
}
func (d *directoryLookup) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	q := url.Values{}
	for _, name := range []string{"email", "directory_id", "name"} {
		if (name == "email") != (d.kind == "member") {
			continue
		}
		var value types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(name), &value)...)
		if value.ValueString() == "" {
			resp.Diagnostics.AddError("Missing lookup value", name+" cannot be empty.")
			return
		}
		q.Set(name, value.ValueString())
	}
	entry, err := d.lookup(ctx, q)
	if err != nil {
		resp.Diagnostics.AddError("Looking up "+d.kind, err.Error())
		return
	}
	id := entry.GroupID
	if d.kind == "member" {
		id = entry.MemberID
		if !strings.EqualFold(entry.Email, q.Get("email")) || entry.Role == "" {
			resp.Diagnostics.AddError("Invalid member", "Expected the verified login and an effective role.")
			return
		}
	} else if entry.DirectoryID != q.Get("directory_id") || entry.Name != q.Get("name") {
		resp.Diagnostics.AddError("Invalid group", "Directory or name mismatch.")
		return
	}
	if id == "" {
		resp.Diagnostics.AddError("Invalid subject", "Missing ID.")
		return
	}
	resp.State.Raw = req.Config.Raw
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("role"), entry.Role)...)
	if d.kind == "member" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("restricted"), entry.Restricted)...)
	}
}
