//go:generate packer-sdc mapstructure-to-hcl2 -type Config

package phron

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/hashicorp/packer-plugin-sdk/common"
	"github.com/hashicorp/packer-plugin-sdk/communicator"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
	"github.com/hashicorp/packer-plugin-sdk/template/config"
	"github.com/hashicorp/packer-plugin-sdk/template/interpolate"

	"github.com/phron-net/packer-plugin-phron/internal/client"
)

// Config is the "phron" builder's configuration.
type Config struct {
	common.PackerConfig `mapstructure:",squash"`
	// The communicator that reaches the temporary Server: SSH, through the
	// Phron API's tunnel unless ssh_direct is set. ssh_username defaults to the
	// source system's login user.
	Comm communicator.Config `mapstructure:",squash"`

	// The API client's client ID. Defaults to the PHRON_CLIENT_ID environment
	// variable.
	ClientID string `mapstructure:"client_id"`
	// The API client's client secret. Defaults to the PHRON_CLIENT_SECRET
	// environment variable.
	ClientSecret string `mapstructure:"client_secret"`
	// The Phron project id shown on the console's API clients page. Defaults to
	// the PHRON_PROJECT_ID environment variable. Ignored when scope is set.
	ProjectID string `mapstructure:"project_id"`
	// The complete OAuth scope. Defaults to the PHRON_SCOPE environment
	// variable.
	Scope string `mapstructure:"scope"`
	// The API base URL. Defaults to the PHRON_ENDPOINT environment variable,
	// then https://api.phron.net.
	Endpoint string `mapstructure:"endpoint"`
	// The OAuth token endpoint. Defaults to the PHRON_TOKEN_URL environment
	// variable.
	TokenURL string `mapstructure:"token_url"`

	// The Workspace (its id) the temporary Server and the Custom Operating
	// System belong to. Empty is the Organization's default Workspace.
	WorkspaceID string `mapstructure:"workspace_id"`
	// The Location (for example "fsn1") the temporary Server is built in and
	// the Custom Operating System is stored in. Required, except with
	// source_custom_operating_system_id, where it defaults to that system's.
	Location string `mapstructure:"location"`

	// The temporary Server's vCPU tier, "shared" (the default) or "dedicated".
	Tier string `mapstructure:"tier"`
	// The temporary Server's vCPUs. Required.
	VCPUs int `mapstructure:"vcpus"`
	// The temporary Server's memory in GiB. Required.
	MemoryGiB int `mapstructure:"memory_gib"`
	// The temporary Server's disk in GiB, which is also the smallest disk a
	// Server created from the result can have. Required.
	DiskGiB int `mapstructure:"disk_gib"`

	// The platform Operating System to start from (ListOperatingSystems), for
	// example "debian-13". Exactly one of this and
	// source_custom_operating_system_id.
	SourceOperatingSystemID string `mapstructure:"source_operating_system_id"`
	// The id of one of your Custom Operating Systems to start from, to layer a
	// build on an earlier one.
	SourceCustomOperatingSystemID string `mapstructure:"source_custom_operating_system_id"`
	// The firmware the temporary Server boots with: "bios", "uefi" or
	// "uefi_secure". Only with source_custom_operating_system_id (a platform
	// Operating System boots as its image does); left out, it is the source's.
	// The built Custom Operating System gets the Server's firmware either way.
	Firmware string `mapstructure:"firmware"`
	// Give the temporary Server a virtual TPM 2.0. Only with
	// source_custom_operating_system_id; left out, it is the source's setting.
	// The built Custom Operating System gets the Server's setting either way.
	TPM config.Trilean `mapstructure:"tpm"`

	// The temporary Server's name. Defaults to "packer-" and a random suffix.
	ServerName string `mapstructure:"server_name"`
	// Cloud-init user data for the temporary Server's first boot, text of at
	// most 64 KiB whose first line is #cloud-config, #!, #cloud-boothook or
	// #include. Packer interpolates it like any string, so write a literal {{
	// as {{ "{{" }}, or use user_data_file, whose content is never interpolated.
	UserData string `mapstructure:"user_data"`
	// A file to read the user data from; its content is used as it is, with no
	// interpolation, so cloud-init's own {{ }} templates survive. Exclusive with
	// user_data.
	UserDataFile string `mapstructure:"user_data_file"`

	// The name of the Custom Operating System that is built, 1 to 63
	// characters. Defaults to "packer-" and the build's time.
	CustomOperatingSystemName string `mapstructure:"custom_operating_system_name"`
	// A description for it.
	CustomOperatingSystemDescription string `mapstructure:"custom_operating_system_description"`
	// Set when the built system does not run cloud-init. By default the result
	// is marked as running cloud-init, so the platform installs a Server's SSH
	// keys and network settings at first boot; ssh_username is then its login
	// user. Run "cloud-init clean" as the last provisioner so the first boot of
	// a new Server counts as a fresh instance.
	DisableCloudInit bool `mapstructure:"disable_cloud_init"`

	// The name of the disk backup taken of the stopped Server. Defaults to the
	// Custom Operating System's name.
	DiskBackupName string `mapstructure:"disk_backup_name"`
	// Keep the disk backup after the Custom Operating System is ready. Off by
	// default: the Custom Operating System holds its own copy of the disk, and a
	// disk backup is billed on its own.
	KeepDiskBackup bool `mapstructure:"keep_disk_backup"`

	// Reach the Server's SSH port directly at its IPv6 address instead of
	// through the API's tunnel. Only for a machine with IPv6 connectivity to
	// the Server and a firewall that allows it.
	SSHDirect bool `mapstructure:"ssh_direct"`

	// How long to wait for the Server to be running. Default 15m.
	ServerTimeout time.Duration `mapstructure:"server_timeout"`
	// How long to wait for the Server to stop after a graceful stop request
	// before it is stopped by force. Default 5m.
	StopTimeout time.Duration `mapstructure:"stop_timeout"`
	// How long to wait for the disk backup. Default 1h.
	DiskBackupTimeout time.Duration `mapstructure:"disk_backup_timeout"`
	// How long to wait for the Custom Operating System to be ready. Default 6h.
	ImportTimeout time.Duration `mapstructure:"import_timeout"`

	// autoUser: ssh_username was not set, so the source's login user is used.
	autoUser bool
	ctx      interpolate.Context
}

// Prepare reads the configuration, fills the defaults and checks it. It
// returns the generated variables provisioners can use ({{ build `ServerID` }}).
func (c *Config) Prepare(raws ...interface{}) ([]string, []string, error) {
	err := config.Decode(c, &config.DecodeOpts{
		PluginType:         "packer.builder.phron",
		Interpolate:        true,
		InterpolateContext: &c.ctx,
		InterpolateFilter: &interpolate.RenderFilter{
			Exclude: []string{"client_secret"},
		},
	}, raws...)
	if err != nil {
		return nil, nil, err
	}

	var errs *packersdk.MultiError
	var warnings []string

	settings := c.settings().FromEnv()
	c.ClientID, c.ClientSecret, c.ProjectID = settings.ClientID, settings.ClientSecret, settings.ProjectID
	c.Scope, c.Endpoint, c.TokenURL = settings.Scope, settings.Endpoint, settings.TokenURL
	for _, e := range settings.Validate() {
		errs = packersdk.MultiErrorAppend(errs, e)
	}
	if c.ClientSecret != "" {
		packersdk.LogSecretFilter.Set(c.ClientSecret)
	}

	// The SSH username is optional here: the login user of the source system
	// is used when it is empty. The communicator wants one, so give it a
	// placeholder that stepResolveSource replaces.
	c.autoUser = c.Comm.SSHUsername == ""
	if c.autoUser {
		c.Comm.SSHUsername = "root"
	}
	if c.Comm.SSHTemporaryKeyPairType == "" {
		c.Comm.SSHTemporaryKeyPairType = "ed25519"
	}
	if c.Comm.SSHTimeout == 0 && c.Comm.SSHHandshakeAttempts == 0 {
		c.Comm.SSHTimeout = 10 * time.Minute
	}
	if es := c.Comm.Prepare(&c.ctx); len(es) > 0 {
		errs = packersdk.MultiErrorAppend(errs, es...)
	}

	switch {
	case c.SourceOperatingSystemID == "" && c.SourceCustomOperatingSystemID == "":
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("set source_operating_system_id or source_custom_operating_system_id"))
	case c.SourceOperatingSystemID != "" && c.SourceCustomOperatingSystemID != "":
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("set only one of source_operating_system_id and source_custom_operating_system_id"))
	}
	c.Firmware = strings.ToLower(c.Firmware)
	switch c.Firmware {
	case "", "bios", "uefi", "uefi_secure":
	default:
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("firmware must be \"bios\", \"uefi\" or \"uefi_secure\", not %q", c.Firmware))
	}
	if c.SourceOperatingSystemID != "" && (c.Firmware != "" || c.TPM != config.TriUnset) {
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("firmware and tpm need source_custom_operating_system_id: a platform Operating System boots as its image does"))
	}
	if c.Location == "" && c.SourceCustomOperatingSystemID == "" {
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("location is required (for example \"fsn1\")"))
	}
	if c.VCPUs <= 0 || c.MemoryGiB <= 0 || c.DiskGiB <= 0 {
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("vcpus, memory_gib and disk_gib are required and must be positive"))
	}
	c.Tier = strings.ToLower(c.Tier)
	if c.Tier == "" {
		c.Tier = "shared"
	}
	if c.Tier != "shared" && c.Tier != "dedicated" {
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("tier must be \"shared\" or \"dedicated\", not %q", c.Tier))
	}

	if c.UserDataFile != "" {
		if c.UserData != "" {
			errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("set only one of user_data and user_data_file"))
		} else if b, err := os.ReadFile(c.UserDataFile); err != nil {
			errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("could not read user_data_file: %w", err))
		} else {
			c.UserData = string(b)
		}
	}
	if len(c.UserData) > 65536 {
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("user data is %d bytes; the limit is 65536", len(c.UserData)))
	}

	if c.ServerName == "" {
		c.ServerName = "packer-" + shortID()
	}
	if c.CustomOperatingSystemName == "" {
		c.CustomOperatingSystemName = fmt.Sprintf("packer-%d", time.Now().Unix())
	}
	if n := len(c.CustomOperatingSystemName); n < 1 || n > 63 {
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("custom_operating_system_name must be 1 to 63 characters"))
	}
	if len(c.ServerName) > 63 {
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("server_name must be at most 63 characters"))
	}
	if c.DiskBackupName == "" {
		c.DiskBackupName = c.CustomOperatingSystemName
	}
	if len(c.DiskBackupName) > 63 {
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("disk_backup_name must be at most 63 characters"))
	}

	if c.ServerTimeout == 0 {
		c.ServerTimeout = 15 * time.Minute
	}
	if c.StopTimeout == 0 {
		c.StopTimeout = 5 * time.Minute
	}
	if c.DiskBackupTimeout == 0 {
		c.DiskBackupTimeout = time.Hour
	}
	if c.ImportTimeout == 0 {
		c.ImportTimeout = 6 * time.Hour
	}

	if errs != nil && len(errs.Errors) > 0 {
		return nil, warnings, errs
	}
	return []string{"ServerID", "ServerAddress", "LoginUser"}, warnings, nil
}

func (c *Config) settings() client.Settings {
	return client.Settings{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		ProjectID:    c.ProjectID,
		Scope:        c.Scope,
		Endpoint:     c.Endpoint,
		TokenURL:     c.TokenURL,
	}
}
