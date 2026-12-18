package provider

import (
	"context"
	"net/http"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

// Against the real API, with TF_ACC=1 and AGENTMAIL_API_KEY set to a test organization's key. It creates a pod with a
// client_id directly, as an application would, looks it up by that client_id, and deletes it.
func TestAccPodDataSource(t *testing.T) {
	if os.Getenv("TF_ACC") == "" || os.Getenv("AGENTMAIL_API_KEY") == "" {
		t.Skip("set TF_ACC and AGENTMAIL_API_KEY")
	}
	ctx := context.Background()
	api := client.New(os.Getenv("AGENTMAIL_BASE_URL"), os.Getenv("AGENTMAIL_API_KEY"), "terraform-provider-agentmail/acc")
	clientID := "tf-acc-" + uuid.NewString()[:8]
	var pod client.Pod
	if err := api.Do(ctx, client.Request{
		Method: http.MethodPost, Path: "/pods", Body: map[string]string{"name": "terraform acceptance test", "client_id": clientID},
	}, &pod); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = api.Do(ctx, client.Request{Method: http.MethodDelete, Path: "/pods/" + pod.PodID}, nil)
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
data "agentmail_pod" "tenant" {
  client_id = "` + clientID + `"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.agentmail_pod.tenant", "pod_id", pod.PodID),
				resource.TestCheckResourceAttr("data.agentmail_pod.tenant", "name", "terraform acceptance test"),
			),
		}},
	})
}
