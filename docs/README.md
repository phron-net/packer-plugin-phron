The Phron plugin builds [Phron](https://phron.net) Custom Operating Systems: it starts a temporary Server, provisions it over SSH through the Phron API's tunnel (so a machine with IPv4 only can build), and saves its disk as a Custom Operating System that Servers are created from.

### Installation

To install this plugin, copy and paste this code into your Packer configuration, then run [`packer init`](https://developer.hashicorp.com/packer/docs/commands/init).

```hcl
packer {
  required_plugins {
    phron = {
      version = ">= 0.1.0"
      source  = "github.com/phron-net/phron"
    }
  }
}
```

Alternatively, install it with `packer plugins install github.com/phron-net/phron`.

### Components

#### Builders

- [phron](builders/phron.mdx) - Builds a Custom Operating System from a temporary Server.

#### Data Sources

- [phron-custom-os](datasources/custom-os.mdx) - Looks up one of your Custom Operating Systems by id or name.

### Authentication

Both components sign in as an API client (a machine user) of your Organization or individual account, with `PHRON_CLIENT_ID` and `PHRON_CLIENT_SECRET` from the environment (or the same-named arguments `client_id` and `client_secret`). `PHRON_ENDPOINT` and `PHRON_TOKEN_URL` are optional. A client of an individual account works in one Workspace: an empty `workspace_id` means that one.
