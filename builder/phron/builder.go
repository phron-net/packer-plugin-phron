// Package phron is the Packer builder that bakes a Phron Custom Operating
// System from a temporary Server.
package phron

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/hashicorp/hcl/v2/hcldec"
	"github.com/hashicorp/packer-plugin-sdk/communicator"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/hashicorp/packer-plugin-sdk/multistep/commonsteps"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"

	phronv1 "github.com/phron-net/api/gen/zonhoren/phron/v1"

	"github.com/phron-net/packer-plugin-phron/internal/client"
)

// BuilderID identifies this builder's artifacts.
const BuilderID = "phron.builder"

// pollInterval is how often a step asks the API for progress; tests shorten it.
var pollInterval = 5 * time.Second

// Builder builds a Custom Operating System.
type Builder struct {
	config Config
	runner multistep.Runner

	// client is set by tests; Run signs in when it is nil.
	client *client.Client
}

// ConfigSpec is the HCL2 schema of the builder's configuration.
func (b *Builder) ConfigSpec() hcldec.ObjectSpec { return b.config.FlatMapstructure().HCL2Spec() }

// Prepare checks the configuration.
func (b *Builder) Prepare(raws ...interface{}) ([]string, []string, error) {
	return b.config.Prepare(raws...)
}

// Run builds the image: create a temporary Server, provision it over SSH
// through the API's tunnel, stop it, save it as a disk backup, turn that into a
// Custom Operating System and delete everything temporary.
func (b *Builder) Run(ctx context.Context, ui packersdk.Ui, hook packersdk.Hook) (packersdk.Artifact, error) {
	cl := b.client
	if cl == nil {
		var err error
		cl, err = client.New(b.config.settings())
		if err != nil {
			return nil, err
		}
	}

	state := new(multistep.BasicStateBag)
	state.Put("config", &b.config)
	state.Put("hook", hook)
	state.Put("ui", ui)

	steps := []multistep.Step{
		&stepResolveSource{api: cl.API, config: &b.config},
		&communicator.StepSSHKeyGen{
			CommConf:            &b.config.Comm,
			SSHTemporaryKeyPair: b.config.Comm.SSHTemporaryKeyPair,
		},
		&stepCreateSSHKey{api: cl.API, config: &b.config},
		&stepCreateServer{api: cl.API, config: &b.config},
		&stepWaitRunning{api: cl.API, config: &b.config},
		&stepTunnel{client: cl, config: &b.config},
		&communicator.StepConnect{
			Config:    &b.config.Comm,
			Host:      serverAddress,
			SSHConfig: b.config.Comm.SSHConfigFunc(),
		},
		new(commonsteps.StepProvision),
		&stepStopServer{api: cl.API, config: &b.config},
		&stepDiskBackup{api: cl.API, config: &b.config},
		&stepCreateCustomOS{api: cl.API, config: &b.config},
	}

	b.runner = commonsteps.NewRunner(steps, b.config.PackerConfig, ui)
	b.runner.Run(ctx, state)

	if err, ok := state.GetOk("error"); ok {
		return nil, err.(error)
	}
	if _, ok := state.GetOk(multistep.StateCancelled); ok {
		// The step's own cleanup removed an unfinished Custom Operating System;
		// one that finished before the cancel is removed here.
		if id, ok := state.GetOk("custom_os_id"); ok {
			art := &Artifact{ID: id.(string), api: cl.API}
			_ = art.Destroy()
		}
		return nil, fmt.Errorf("the build was cancelled")
	}
	if _, ok := state.GetOk(multistep.StateHalted); ok {
		return nil, fmt.Errorf("the build was halted")
	}

	id, ok := state.GetOk("custom_os_id")
	if !ok {
		return nil, fmt.Errorf("the build ended without a Custom Operating System")
	}
	data := map[string]interface{}{
		"custom_operating_system_id": id.(string),
	}
	if g, ok := state.GetOk("generated_data"); ok {
		data["generated_data"] = g
	}
	return &Artifact{
		ID:        id.(string),
		Name:      state.Get("custom_os_name").(string),
		Location:  state.Get("custom_os_location").(string),
		api:       cl.API,
		StateData: data,
	}, nil
}

// serverAddress is the communicator's host: the Server's address inside its /64.
func serverAddress(state multistep.StateBag) (string, error) {
	srv, ok := state.Get("server").(*phronv1.Server)
	if !ok || srv.GetSshAddress() == "" {
		return "", fmt.Errorf("the Server has no address yet")
	}
	return srv.GetSshAddress(), nil
}

func shortID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
