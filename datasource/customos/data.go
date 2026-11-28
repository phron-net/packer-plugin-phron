//go:generate packer-sdc mapstructure-to-hcl2 -type Config,DatasourceOutput

// Package customos is the "phron-custom-os" data source: it looks up one of
// your Custom Operating Systems by id or by name, so a template can build on
// the newest one.
package customos

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/hashicorp/hcl/v2/hcldec"
	"github.com/hashicorp/packer-plugin-sdk/hcl2helper"
	"github.com/hashicorp/packer-plugin-sdk/template/config"
	"github.com/zclconf/go-cty/cty"

	phronv1 "github.com/phron-net/api/gen/zonhoren/phron/v1"

	"github.com/phron-net/packer-plugin-phron/internal/client"
)

// Config is the data source's configuration.
type Config struct {
	// The API client's client ID. Defaults to the PHRON_CLIENT_ID environment
	// variable.
	ClientID string `mapstructure:"client_id"`
	// The API client's client secret. Defaults to the PHRON_CLIENT_SECRET
	// environment variable.
	ClientSecret string `mapstructure:"client_secret"`
	// The Phron project id from the console's API clients page. Defaults to the
	// PHRON_PROJECT_ID environment variable.
	ProjectID string `mapstructure:"project_id"`
	// The complete OAuth scope. Defaults to the PHRON_SCOPE environment variable.
	Scope string `mapstructure:"scope"`
	// The API base URL. Defaults to the PHRON_ENDPOINT environment variable.
	Endpoint string `mapstructure:"endpoint"`
	// The OAuth token endpoint. Defaults to the PHRON_TOKEN_URL environment
	// variable.
	TokenURL string `mapstructure:"token_url"`

	// The Custom Operating System's id. Exclusive with name.
	ID string `mapstructure:"id"`
	// Its name. When several have it, the newest ready one is returned.
	Name string `mapstructure:"name"`
	// Only look in this Workspace; empty is every Workspace of the Organization.
	WorkspaceID string `mapstructure:"workspace_id"`
}

// Datasource is the data source.
type Datasource struct {
	config Config

	// api is set by tests.
	api client.API
}

// DatasourceOutput is what the data source returns.
type DatasourceOutput struct {
	// The id to pass as source_custom_operating_system_id, or to a Server.
	ID string `mapstructure:"id"`
	// Its name.
	Name string `mapstructure:"name"`
	// Its description.
	Description string `mapstructure:"description"`
	// Its Workspace's id.
	WorkspaceID string `mapstructure:"workspace_id"`
	// Its Location.
	Location string `mapstructure:"location"`
	// Its state: IMPORTING, READY or FAILED.
	State string `mapstructure:"state"`
	// The user its Servers' SSH keys are installed for.
	LoginUser string `mapstructure:"login_user"`
	// Whether it runs cloud-init.
	CloudInit bool `mapstructure:"cloud_init"`
	// The smallest disk, in GiB, a Server created from it can have.
	MinDiskGiB int `mapstructure:"min_disk_gib"`
	// When it was created, RFC 3339.
	CreatedAt string `mapstructure:"created_at"`
}

// ConfigSpec is the HCL2 schema of the configuration.
func (d *Datasource) ConfigSpec() hcldec.ObjectSpec { return d.config.FlatMapstructure().HCL2Spec() }

// Configure reads and checks the configuration.
func (d *Datasource) Configure(raws ...interface{}) error {
	if err := config.Decode(&d.config, nil, raws...); err != nil {
		return err
	}
	if (d.config.ID == "") == (d.config.Name == "") {
		return fmt.Errorf("set exactly one of id and name")
	}
	if d.api == nil {
		if errs := d.config.settings().Validate(); len(errs) > 0 {
			return errs[0]
		}
	}
	return nil
}

// OutputSpec is the HCL2 schema of the output.
func (d *Datasource) OutputSpec() hcldec.ObjectSpec {
	return (&DatasourceOutput{}).FlatMapstructure().HCL2Spec()
}

// Execute looks the Custom Operating System up.
func (d *Datasource) Execute() (cty.Value, error) {
	api := d.api
	if api == nil {
		cl, err := client.New(d.config.settings())
		if err != nil {
			return cty.NullVal(cty.EmptyObject), err
		}
		api = cl.API
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cos, err := d.find(ctx, api)
	if err != nil {
		return cty.NullVal(cty.EmptyObject), err
	}
	out := DatasourceOutput{
		ID:          cos.GetId(),
		Name:        cos.GetName(),
		Description: cos.GetDescription(),
		WorkspaceID: cos.GetWorkspaceId(),
		Location:    cos.GetLocation(),
		State:       stateName(cos.GetState()),
		LoginUser:   cos.GetLoginUser(),
		CloudInit:   cos.GetCloudInit(),
		MinDiskGiB:  int(cos.GetMinDiskGib()),
	}
	if t := cos.GetCreatedAt(); t != nil {
		out.CreatedAt = t.AsTime().Format(time.RFC3339)
	}
	return hcl2helper.HCL2ValueFromConfig(out, d.OutputSpec()), nil
}

func (d *Datasource) find(ctx context.Context, api client.API) (*phronv1.CustomOperatingSystem, error) {
	if d.config.ID != "" {
		resp, err := api.GetCustomOperatingSystem(ctx, connect.NewRequest(&phronv1.GetCustomOperatingSystemRequest{CustomOperatingSystemId: d.config.ID}))
		if err != nil {
			return nil, client.Describe("could not read the Custom Operating System", err)
		}
		return resp.Msg.GetCustomOperatingSystem(), nil
	}
	resp, err := api.ListCustomOperatingSystems(ctx, connect.NewRequest(&phronv1.ListCustomOperatingSystemsRequest{WorkspaceId: d.config.WorkspaceID}))
	if err != nil {
		return nil, client.Describe("could not list the Custom Operating Systems", err)
	}
	// The list is newest first: take the first ready one with the name.
	var named *phronv1.CustomOperatingSystem
	for _, cos := range resp.Msg.GetCustomOperatingSystems() {
		if cos.GetName() != d.config.Name {
			continue
		}
		if cos.GetState() == phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_READY {
			return cos, nil
		}
		if named == nil {
			named = cos
		}
	}
	if named != nil {
		return named, nil
	}
	return nil, fmt.Errorf("there is no Custom Operating System named %q", d.config.Name)
}

func stateName(s phronv1.CustomOperatingSystemState) string {
	switch s {
	case phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_IMPORTING:
		return "IMPORTING"
	case phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_READY:
		return "READY"
	case phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_FAILED:
		return "FAILED"
	}
	return "UNSPECIFIED"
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
