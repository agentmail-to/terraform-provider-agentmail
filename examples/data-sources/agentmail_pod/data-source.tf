# The pod the application created for a tenant, with the tenant's ID as its client_id.
data "agentmail_pod" "acme" {
  client_id = "tenant-acme"
}

# A webhook for that tenant's mail only.
resource "agentmail_webhook" "acme" {
  url         = "https://acme.example.com/webhooks/agentmail"
  event_types = ["message.received"]
  pod_ids     = [data.agentmail_pod.acme.pod_id]
}
