// Package version holds the plugin's version, set at release time.
package version

import "github.com/hashicorp/packer-plugin-sdk/version"

var (
	// Version is the main version number that is being run at the moment.
	Version = "0.0.1"

	// VersionPrerelease is a pre-release marker for the version. If this is ""
	// (empty string) then it means that it is a final release. Otherwise, this
	// is a pre-release such as "dev" (in development), "beta", "rc1", etc.
	VersionPrerelease = "dev"

	// VersionMetadata is optional build metadata.
	VersionMetadata = ""

	// PluginVersion is the version in the form the Packer SDK wants.
	PluginVersion = version.NewPluginVersion(Version, VersionPrerelease, VersionMetadata)
)
