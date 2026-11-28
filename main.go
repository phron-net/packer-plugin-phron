// Command packer-plugin-phron is a Packer plugin for Phron (https://phron.net):
// the "phron" builder bakes a Custom Operating System from a temporary Server,
// and the "phron-custom-os" data source looks one up.
package main

import (
	"fmt"
	"os"

	"github.com/hashicorp/packer-plugin-sdk/plugin"

	"github.com/phron-net/packer-plugin-phron/builder/phron"
	"github.com/phron-net/packer-plugin-phron/datasource/customos"
	"github.com/phron-net/packer-plugin-phron/version"
)

func main() {
	pps := plugin.NewSet()
	pps.RegisterBuilder(plugin.DEFAULT_NAME, new(phron.Builder))
	pps.RegisterDatasource("custom-os", new(customos.Datasource))
	pps.SetVersion(version.PluginVersion)
	if err := pps.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}
