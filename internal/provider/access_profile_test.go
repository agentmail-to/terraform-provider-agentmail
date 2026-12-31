package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func (f *fakeAPI) handleProfiles(w http.ResponseWriter, r *http.Request, path string) bool {
	switch path {
	case "/groups":
		writeJSON(w, 200, map[string]any{"groups": []directoryEntry{{GroupID: "dir:g", Name: "Humans", DirectoryID: "dir"}}})
		return true
	case "/members":
		body := map[string]any{"members": []directoryEntry{{MemberID: "mem", Role: "org:restricted_member", Email: r.URL.Query().Get("email"), Restricted: true}}}
		if r.URL.Query().Get("email") == "duplicate@example.com" && r.URL.Query().Get("page_token") == "" {
			body["next_page_token"] = "second"
		}
		writeJSON(w, 200, body)
		return true
	}
	if !strings.HasPrefix(path, "/members/mem/access-profiles") && !strings.HasPrefix(path, "/groups/dir:g/access-profiles") {
		return false
	}
	if f.profiles == nil {
		f.profiles = map[string]profile{}
	}
	p, ok := f.profiles[path]
	if r.Method != http.MethodPost && !ok {
		writeJSON(w, 404, map[string]string{"name": "AccessProfileNotFoundError"})
		return true
	}
	if ok && r.Method != http.MethodGet && r.Header.Get("If-Match") != p.Revision {
		writeJSON(w, 409, nil)
		return true
	}
	switch r.Method {
	case http.MethodPost:
		_ = json.NewDecoder(r.Body).Decode(&p)
		p.ProfileID = "profile"
		p.Revision = "first"
		f.profiles[path+"/profile"] = p
	case http.MethodPatch:
		p.Permissions = nil
		_ = json.NewDecoder(r.Body).Decode(&p)
		p.Revision = "second"
		f.profiles[path] = p
	case http.MethodDelete:
		delete(f.profiles, path)
		w.WriteHeader(204)
		return true
	}
	writeJSON(w, 200, p)
	return true
}

func TestAccessProfiles(t *testing.T) {
	for _, kind := range []string{"member", "group"} {
		t.Run(kind, func(t *testing.T) {
			api := newFakeAPI(t)
			lookup := `email = "a@example.com"`
			if kind == "group" {
				lookup = "directory_id = \"dir\"\n name = \"Humans\""
			}
			name := "agentmail_" + kind + "_access_profile.test"
			config := api.providerConfig() + fmt.Sprintf(`
data "agentmail_%[1]s" "test" {
 %[2]s
}
resource "agentmail_%[1]s_access_profile" "test" {
 subject_id = data.agentmail_%[1]s.test.id
 client_id = "own"
 pod_id = "%[3]s"
 name = "Own"
 permissions = { inbox_read = true, message_read = true }
}
`, kind, lookup, tenantPodID)
			updated := strings.Replace(config, ", message_read = true", "", 1)
			resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: api.factories(), Steps: []resource.TestStep{
				{Config: config, Check: resource.TestCheckResourceAttr(name, "revision", "first")},
				{Config: updated, Check: resource.ComposeTestCheckFunc(resource.TestCheckResourceAttr(name, "revision", "second"), resource.TestCheckResourceAttr(name, "permissions.%", "1"))},
				{ResourceName: name, ImportState: true, ImportStateVerify: true},
				{Config: updated, PlanOnly: true},
			}})
		})
	}
}
func TestMemberAmbiguous(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: api.factories(), Steps: []resource.TestStep{
		{Config: api.providerConfig() + `data "agentmail_member" "test" {email="duplicate@example.com"}`, ExpectError: regexp.MustCompile("exactly one")},
	}})
}

func TestEditImportedLegacyProfile(t *testing.T) {
	api := newFakeAPI(t)
	api.profiles = map[string]profile{"/members/mem/access-profiles/profile": {
		ProfileID: "profile", Revision: "first", Name: "Imported", Scope: map[string]string{"pod_id": tenantPodID}, Permissions: map[string]bool{"message_read": true},
	}}
	config := api.providerConfig() + `resource "agentmail_member_access_profile" "legacy" {
 subject_id = "mem"
 pod_id = "` + tenantPodID + `"
 name = "Imported"
 permissions = { message_read = false }
}`
	const addr = "agentmail_member_access_profile.legacy"
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: api.factories(), Steps: []resource.TestStep{
		{Config: config, ResourceName: addr, ImportState: true, ImportStateId: "mem/profile", ImportStatePersist: true},
		{Config: config, Check: resource.TestCheckResourceAttr(addr, "revision", "second")},
		{Config: strings.Replace(config, tenantPodID, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", 1), PlanOnly: true, ExpectError: regexp.MustCompile("Missing client_id")},
	}})
}
