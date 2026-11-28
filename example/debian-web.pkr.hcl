# A Debian 13 image with nginx installed, saved as a Phron Custom Operating
# System. Build it with:
#
#   export PHRON_CLIENT_ID=...       # an API client of your Organization
#   export PHRON_CLIENT_SECRET=...
#   export PHRON_PROJECT_ID=...      # shown on the console's API clients page
#   packer init example
#   packer build -var location=fsn1 example

packer {
  required_plugins {
    phron = {
      source  = "github.com/phron-net/phron"
      version = ">= 0.1.0"
    }
  }
}

variable "location" {
  type        = string
  description = "The Location (for example fsn1) the temporary Server runs in and the image is stored in."
}

source "phron" "debian_web" {
  # Where to build: size of the temporary Server, from the size rules in effect.
  location   = var.location
  tier       = "shared"
  vcpus      = 2
  memory_gib = 4
  disk_gib   = 20

  # What to start from: a platform Operating System (or, instead,
  # source_custom_operating_system_id to layer on an earlier image).
  source_operating_system_id = "debian-13"

  # Runs once at the temporary Server's first boot, before SSH is used.
  user_data = <<-EOT
    #cloud-config
    package_update: true
    packages:
      - ca-certificates
  EOT

  # What to call the result. ssh_username is left out: the source system's own
  # login user (for example "debian") is used.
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
      # Make the first boot of every new Server a fresh instance: cloud-init runs
      # again and installs that Server's SSH keys and network settings.
      "sudo cloud-init clean --logs --seed",
      "sudo truncate -s 0 /etc/machine-id",
    ]
  }

  # Write the new image's id where a pipeline can read it.
  post-processor "manifest" {
    output = "manifest.json"
  }
}
