package phron

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hashicorp/packer-plugin-sdk/acctest"
)

// The acceptance test builds a real Custom Operating System and bills for it
// (a few minutes of a small Server and the stored disk). It runs only with
// PACKER_ACC=1, a packer binary on PATH, the plugin installed (make dev), and
// PHRON_CLIENT_ID, PHRON_CLIENT_SECRET, PHRON_PROJECT_ID and PHRON_ACC_LOCATION
// set. Start it with `make testacc`.
func TestAccBuilder(t *testing.T) {
	if os.Getenv("PACKER_ACC") != "" {
		for _, name := range []string{"PHRON_CLIENT_ID", "PHRON_CLIENT_SECRET", "PHRON_PROJECT_ID", "PHRON_ACC_LOCATION"} {
			if os.Getenv(name) == "" {
				t.Fatalf("the acceptance test needs %s", name)
			}
		}
	}
	template := fmt.Sprintf(`
source "phron" "acc" {
  source_operating_system_id   = "debian-13"
  location                     = %q
  vcpus                        = 1
  memory_gib                   = 2
  disk_gib                     = 10
  custom_operating_system_name = "packer-acc"
}

build {
  sources = ["source.phron.acc"]

  provisioner "shell" {
    inline = ["echo built by packer > /tmp/packer-acc", "sudo cloud-init clean --logs --seed"]
  }
}
`, os.Getenv("PHRON_ACC_LOCATION"))

	acctest.TestPlugin(t, &acctest.PluginTestCase{
		Name:     "phron_builder_basic_test",
		Template: template,
		Type:     "phron",
		Check: func(buildCommand *exec.Cmd, logfile string) error {
			if buildCommand.ProcessState != nil && buildCommand.ProcessState.ExitCode() != 0 {
				return fmt.Errorf("bad exit code, logfile: %s", logfile)
			}
			logs, err := os.ReadFile(logfile)
			if err != nil {
				return fmt.Errorf("unable to read %s", logfile)
			}
			if !strings.Contains(string(logs), "A Phron Custom Operating System") {
				return fmt.Errorf("the build did not report an artifact; logfile: %s", logfile)
			}
			return nil
		},
	})
}
