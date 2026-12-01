# Packer plugin for Phron

Build a [Phron](https://phron.net) **Custom Operating System** with [Packer](https://developer.hashicorp.com/packer): the `phron` builder starts a temporary Server, runs your provisioners over SSH, stops the Server, takes an on-demand disk backup of it, turns that into a Custom Operating System and deletes everything temporary. The artifact is the Custom Operating System's id, which a Server is created from (`custom_operating_system_id`).

It works from a machine with **IPv4 only**, such as a typical CI runner. A Phron Server has an IPv6 address and no IPv4 address, so the plugin reaches its SSH port through the Phron API's tunnel (`wss://api.phron.net/servers/<id>/tunnel`), signed in with the same OAuth client as the API calls. No bastion host and no `ProxyCommand` are needed. On a machine with IPv6 you can set `ssh_direct = true` to connect directly.

## Install

```hcl
packer {
  required_plugins {
    phron = {
      source  = "github.com/phron-net/phron"
      version = ">= 0.1.0"
    }
  }
}
```

Then run `packer init`, or install by hand with `packer plugins install github.com/phron-net/phron`.

## Sign in

Create an API client (a machine user) of your Organization on the console's **API clients** page, with a Role that may create Servers, disk backups and Custom Operating Systems and open the SSH tunnel (Admin or Developer). Give Packer its credentials through the environment, the same names the [Terraform provider](https://github.com/phron-net/terraform-provider-phron) and the [`phron` command](https://github.com/phron-net/phron-cli) use:

| Variable | Meaning | Default |
|---|---|---|
| `PHRON_CLIENT_ID` | the API client's client ID | required |
| `PHRON_CLIENT_SECRET` | its client secret | required |
| `PHRON_PROJECT_ID` | the project id on the API clients page; builds the scope | required unless `PHRON_SCOPE` is set |
| `PHRON_SCOPE` | the complete OAuth scope | built from `PHRON_PROJECT_ID` |
| `PHRON_ENDPOINT` | the API base URL | `https://api.phron.net` |
| `PHRON_TOKEN_URL` | the OAuth token endpoint | `https://auth.atestum.com/oauth/v2/token` |

Each can also be set in the source block (`client_id`, `client_secret`, `project_id`, `scope`, `endpoint`, `token_url`); prefer the environment for the secret.

## Example

```hcl
packer {
  required_plugins {
    phron = {
      source  = "github.com/phron-net/phron"
      version = ">= 0.1.0"
    }
  }
}

variable "location" {
  type = string
}

source "phron" "debian_web" {
  location   = var.location
  tier       = "shared"
  vcpus      = 2
  memory_gib = 4
  disk_gib   = 20

  source_operating_system_id = "debian-13"

  user_data = <<-EOT
    #cloud-config
    package_update: true
    packages:
      - ca-certificates
  EOT

  custom_operating_system_name        = "debian-web-${formatdate("YYYYMMDD-hhmm", timestamp())}"
  custom_operating_system_description = "Debian 13 with nginx"
}

build {
  sources = ["source.phron.debian_web"]

  provisioner "shell" {
    inline = [
      "cloud-init status --wait",
      "sudo apt-get update",
      "sudo apt-get install -y nginx",
      "sudo systemctl enable nginx",
      "sudo cloud-init clean --logs --seed",
      "sudo truncate -s 0 /etc/machine-id",
    ]
  }

  post-processor "manifest" {
    output = "manifest.json"
  }
}
```

The same template is in [`example/debian-web.pkr.hcl`](example/debian-web.pkr.hcl). `manifest.json` ends up holding the new image's id as `artifact_id`.

Create a Server from the result by passing that id as `custom_operating_system_id` to `CreateServer` (or the Terraform provider's `phron_server`). A Server created from a Custom Operating System must be in the same Location and Workspace.

## What a build does

1. Looks up the source (a platform Operating System, or one of your Custom Operating Systems) and its login user.
2. Creates an in-memory SSH key pair and registers the public key as a temporary SSH key named `packer-<random>`.
3. Creates the temporary Server with that key and your `user_data`, and waits until it is running.
4. Connects with the SSH communicator through the API's tunnel and runs the provisioners.
5. Stops the Server (gracefully, then by force after `stop_timeout`), takes an on-demand disk backup and waits for it.
6. Saves the disk backup as a Custom Operating System and waits until it is `READY`.
7. Deletes the disk backup (unless `keep_disk_backup`), the Server and the temporary SSH key. If the build fails or is cancelled, they are deleted too, together with an unfinished Custom Operating System.

Everything the build creates is billed while it exists: the temporary Server by the hour, the disk backup and the Custom Operating System by stored GiB. If Packer is killed without cleaning up, delete the leftovers (a Server, a disk backup and an SSH key named `packer-...`) in the console.

## Things to know

- **cloud-init.** By default the result is marked as running cloud-init, so the platform installs each new Server's SSH keys and network settings at its first boot, and `ssh_username` (default: the source's login user) becomes its login user. cloud-init runs once per instance: finish the build with `cloud-init clean` (as above) so a new Server counts as a fresh instance. For an image without cloud-init set `disable_cloud_init = true`; Servers created from it get no SSH key, so such an image must set up its own access.
- **The Server's firewall** must accept SSH from the tunnel. A Server with no firewall rules, or one that allows port 22 from anywhere, works as it is.
- **The tunnel** carries port 22 only and closes after 12 hours.
- **User data** (`user_data`, or `user_data_file`) runs once at the temporary Server's first boot. Packer interpolates `user_data` like any string, so for cloud-init's own `{{ }}` templates use `user_data_file`, whose content is passed unchanged. It is not a place for secrets.
- **Source Custom Operating System.** `source_custom_operating_system_id` layers a build on an earlier image; it must be `READY`, in the build's Location, and run cloud-init.

## Configuration

The full reference is in [`docs/builders/phron.mdx`](docs/builders/phron.mdx); the data source is in [`docs/datasources/custom-os.mdx`](docs/datasources/custom-os.mdx).

## Development

The HCL2 specs (`*.hcl2spec.go`) are generated from the configuration structs by `packer-sdc` and are not committed:

```sh
make generate   # installs packer-sdc and runs go generate
make test
make dev        # builds and installs the plugin into Packer
make testacc    # builds and bills a real image; needs PHRON_* and PHRON_ACC_LOCATION
```

CI (GitHub-hosted) checks formatting, `go vet`, the unit tests, `packer-sdc plugin-check` and a GoReleaser snapshot build on every push. A release is a pushed `v*` tag.

## License

Apache-2.0.
