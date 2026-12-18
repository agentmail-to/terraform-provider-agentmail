# Terraform provider for AgentMail

Manage [AgentMail](https://agentmail.to) organization configuration with Terraform or OpenTofu.

```hcl
terraform {
  required_providers {
    agentmail = {
      source  = "agentmail-to/agentmail"
      version = "~> 0.1"
    }
  }
}

provider "agentmail" {
  api_key = var.agentmail_api_key # or AGENTMAIL_API_KEY
}
```

See the [documentation on the Terraform Registry](https://registry.terraform.io/providers/agentmail-to/agentmail/latest/docs).

## Development

Requires Go (the version in `go.mod`; `GOTOOLCHAIN=auto` fetches it) and Terraform or OpenTofu.

```sh
go build ./...
go test ./...          # unit tests
go generate ./...      # regenerate docs/ after changing a schema, templates/ or examples/
```

Acceptance tests create real objects in an AgentMail organization, so point them at a test organization:

```sh
TF_ACC=1 AGENTMAIL_API_KEY=<test organization key> go test ./... -v -timeout 30m
```

To try a local build, add a `dev_overrides` block for `agentmail-to/agentmail` to `~/.terraformrc`, pointing at the
directory `go install` writes to.

## Releasing

Push a tag such as `v1.0.0`. The `release` workflow builds every platform with GoReleaser, signs the checksums with
the repository's GPG key and publishes a GitHub release, which the Terraform and OpenTofu registries pick up.
