package phron

import (
	"context"
	"fmt"

	"connectrpc.com/connect"

	phronv1 "github.com/phron-net/api/gen/zonhoren/phron/v1"

	"github.com/phron-net/packer-plugin-phron/internal/client"
)

// Artifact is the Custom Operating System a build made. Its id is what a
// Server is created from (custom_operating_system_id).
type Artifact struct {
	ID       string
	Name     string
	Location string

	// StateData is what post-processors can read through State.
	StateData map[string]interface{}

	api client.API
}

// BuilderId identifies the builder.
func (a *Artifact) BuilderId() string { return BuilderID }

// Files is empty: the image lives in Phron.
func (a *Artifact) Files() []string { return nil }

// Id is the Custom Operating System's id.
func (a *Artifact) Id() string { return a.ID }

// String describes the artifact for the end of a build.
func (a *Artifact) String() string {
	return fmt.Sprintf("A Phron Custom Operating System: %s (%q in %s)", a.ID, a.Name, a.Location)
}

// State returns a named piece of build data.
func (a *Artifact) State(name string) interface{} { return a.StateData[name] }

// Destroy deletes the Custom Operating System.
func (a *Artifact) Destroy() error {
	if a.api == nil || a.ID == "" {
		return nil
	}
	ctx, cancel := cleanupContext()
	defer cancel()
	_, err := a.api.DeleteCustomOperatingSystem(ctx, connect.NewRequest(&phronv1.DeleteCustomOperatingSystemRequest{CustomOperatingSystemId: a.ID}))
	if err != nil && !client.IsNotFound(err) {
		return client.Describe("could not delete the Custom Operating System "+a.ID, err)
	}
	return nil
}
