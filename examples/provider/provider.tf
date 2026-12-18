terraform {
  required_providers {
    agentmail = {
      source  = "agentmail-to/agentmail"
      version = "~> 0.1"
    }
  }
}

# One provider configuration per organization, each with that organization's API key.
provider "agentmail" {
  alias   = "prod"
  api_key = var.agentmail_prod_api_key # or the AGENTMAIL_API_KEY environment variable
}

provider "agentmail" {
  alias    = "eu"
  api_key  = var.agentmail_eu_api_key
  base_url = "https://api.agentmail.eu"
}
