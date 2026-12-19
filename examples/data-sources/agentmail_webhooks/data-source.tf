data "agentmail_webhooks" "all" {}

# Webhooks AgentMail disabled after their deliveries failed for 5 days, for example.
output "disabled_webhooks" {
  value = [for w in data.agentmail_webhooks.all.webhooks : w.url if !w.enabled]
}
