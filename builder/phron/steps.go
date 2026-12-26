package phron

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
	"github.com/hashicorp/packer-plugin-sdk/template/config"
	"github.com/hashicorp/packer-plugin-sdk/uuid"

	phronv1 "github.com/phron-net/api/gen/zonhoren/phron/v1"

	"github.com/phron-net/packer-plugin-phron/internal/client"
	"github.com/phron-net/packer-plugin-phron/internal/socks"
)

func halt(state multistep.StateBag, ui packersdk.Ui, err error) multistep.StepAction {
	state.Put("error", err)
	ui.Error(err.Error())
	return multistep.ActionHalt
}

// ---- resolve the source -------------------------------------------------

// stepResolveSource checks the source system, finds its login user and fixes
// the Location.
type stepResolveSource struct {
	api    client.API
	config *Config
}

func (s *stepResolveSource) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packersdk.Ui)
	c := s.config
	var loginUser string
	var minDisk int32

	if c.SourceCustomOperatingSystemID != "" {
		resp, err := s.api.GetCustomOperatingSystem(ctx, connect.NewRequest(&phronv1.GetCustomOperatingSystemRequest{
			CustomOperatingSystemId: c.SourceCustomOperatingSystemID,
		}))
		if err != nil {
			return halt(state, ui, client.Describe("could not read the source Custom Operating System", err))
		}
		src := resp.Msg.GetCustomOperatingSystem()
		if src.GetState() != phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_READY {
			return halt(state, ui, fmt.Errorf("the source Custom Operating System %q is %s, not ready", src.GetName(), src.GetState()))
		}
		if c.Location == "" {
			c.Location = src.GetLocation()
		} else if c.Location != src.GetLocation() {
			return halt(state, ui, fmt.Errorf("the source Custom Operating System is in %q; location is %q (copy it to the other Location first)", src.GetLocation(), c.Location))
		}
		if c.Comm.Type == "ssh" && !src.GetCloudInit() {
			return halt(state, ui, fmt.Errorf("the source Custom Operating System does not run cloud-init, so no SSH key can be installed on the temporary Server; use communicator = \"none\" or a source that runs cloud-init"))
		}
		loginUser, minDisk = src.GetLoginUser(), src.GetMinDiskGib()
		ui.Say(fmt.Sprintf("Source: Custom Operating System %q (%s)", src.GetName(), src.GetId()))
	} else {
		resp, err := s.api.ListOperatingSystems(ctx, connect.NewRequest(&phronv1.ListOperatingSystemsRequest{}))
		if err != nil {
			return halt(state, ui, client.Describe("could not list the Operating Systems", err))
		}
		var ids []string
		found := false
		for _, os := range resp.Msg.GetOperatingSystems() {
			ids = append(ids, os.GetId())
			if os.GetId() == c.SourceOperatingSystemID {
				found = true
				loginUser, minDisk = os.GetLoginUser(), os.GetMinDiskGib()
				ui.Say(fmt.Sprintf("Source: Operating System %q", os.GetDisplayName()))
			}
		}
		if !found {
			return halt(state, ui, fmt.Errorf("there is no Operating System %q; the available ones are: %s", c.SourceOperatingSystemID, strings.Join(ids, ", ")))
		}
	}

	if minDisk > 0 && int32(c.DiskGiB) < minDisk {
		return halt(state, ui, fmt.Errorf("disk_gib is %d; the source needs at least %d", c.DiskGiB, minDisk))
	}
	if c.autoUser {
		if loginUser == "" {
			return halt(state, ui, fmt.Errorf("the source names no login user; set ssh_username"))
		}
		c.Comm.SSHUsername = loginUser
	}
	state.Put("login_user", c.Comm.SSHUsername)
	return multistep.ActionContinue
}

func (s *stepResolveSource) Cleanup(multistep.StateBag) {}

// ---- the temporary SSH key ----------------------------------------------

// stepCreateSSHKey registers the in-memory public key with the API and
// deletes it at the end.
type stepCreateSSHKey struct {
	api    client.API
	config *Config
	keyID  string
}

func (s *stepCreateSSHKey) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packersdk.Ui)
	pub := strings.TrimSpace(string(s.config.Comm.SSHPublicKey))
	if pub == "" {
		return halt(state, ui, fmt.Errorf("there is no SSH public key to register"))
	}
	ui.Say("Registering the temporary SSH key...")
	resp, err := s.api.CreateSshKey(ctx, connect.NewRequest(&phronv1.CreateSshKeyRequest{
		Name:      "packer-" + shortID(),
		PublicKey: pub,
		// A Server installs only the keys of its own Workspace.
		WorkspaceId: s.config.WorkspaceID,
	}))
	if err != nil {
		return halt(state, ui, client.Describe("could not register the temporary SSH key", err))
	}
	s.keyID = resp.Msg.GetSshKey().GetId()
	state.Put("ssh_key_id", s.keyID)
	return multistep.ActionContinue
}

func (s *stepCreateSSHKey) Cleanup(state multistep.StateBag) {
	if s.keyID == "" {
		return
	}
	ui := state.Get("ui").(packersdk.Ui)
	ctx, cancel := cleanupContext()
	defer cancel()
	ui.Say("Deleting the temporary SSH key...")
	if _, err := s.api.DeleteSshKey(ctx, connect.NewRequest(&phronv1.DeleteSshKeyRequest{SshKeyId: s.keyID})); err != nil && !client.IsNotFound(err) {
		ui.Error(client.Describe("could not delete the temporary SSH key "+s.keyID, err).Error())
	}
	s.keyID = ""
}

// ---- the temporary Server -----------------------------------------------

// stepCreateServer creates the Server with the temporary key and the user
// data, and deletes it at the end.
type stepCreateServer struct {
	api      client.API
	config   *Config
	serverID string
}

func (s *stepCreateServer) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packersdk.Ui)
	c := s.config
	tier := phronv1.ServerTier_SERVER_TIER_SHARED
	if c.Tier == "dedicated" {
		tier = phronv1.ServerTier_SERVER_TIER_DEDICATED
	}
	req := &phronv1.CreateServerRequest{
		Name:        c.ServerName,
		SshKeyIds:   []string{state.Get("ssh_key_id").(string)},
		RequestId:   uuid.TimeOrderedUUID(),
		Location:    c.Location,
		WorkspaceId: c.WorkspaceID,
		UserData:    c.UserData,
		Size: &phronv1.ServerSize{
			Tier:      tier,
			Vcpus:     int32(c.VCPUs),
			MemoryGib: int32(c.MemoryGiB),
			DiskGib:   int32(c.DiskGiB),
		},
	}
	if c.SourceCustomOperatingSystemID != "" {
		req.CustomOperatingSystemId = c.SourceCustomOperatingSystemID
		switch c.Firmware {
		case "bios":
			req.Firmware = phronv1.ServerFirmware_SERVER_FIRMWARE_BIOS
		case "uefi":
			req.Firmware = phronv1.ServerFirmware_SERVER_FIRMWARE_UEFI
		case "uefi_secure":
			req.Firmware = phronv1.ServerFirmware_SERVER_FIRMWARE_UEFI_SECURE
		}
		if c.TPM != config.TriUnset {
			tpm := c.TPM == config.TriTrue
			req.Tpm = &tpm
		}
	} else {
		req.OperatingSystemId = c.SourceOperatingSystemID
	}
	ui.Say(fmt.Sprintf("Creating the temporary Server %q in %s...", c.ServerName, c.Location))
	resp, err := s.api.CreateServer(ctx, connect.NewRequest(req))
	if err != nil {
		return halt(state, ui, client.Describe("could not create the Server", err))
	}
	srv := resp.Msg.GetServer()
	s.serverID = srv.GetId()
	state.Put("server_id", s.serverID)
	state.Put("server", srv)
	ui.Say(fmt.Sprintf("Created Server %s.", s.serverID))
	return multistep.ActionContinue
}

func (s *stepCreateServer) Cleanup(state multistep.StateBag) {
	if s.serverID == "" {
		return
	}
	ui := state.Get("ui").(packersdk.Ui)
	ctx, cancel := cleanupContext()
	defer cancel()
	ui.Say("Deleting the temporary Server...")
	if _, err := s.api.DeleteServer(ctx, connect.NewRequest(&phronv1.DeleteServerRequest{ServerId: s.serverID})); err != nil {
		if !client.IsNotFound(err) {
			ui.Error(client.Describe("could not delete the temporary Server "+s.serverID+" (delete it yourself)", err).Error())
		}
		return
	}
	// Wait for the teardown, so the run does not end with a Server still billed.
	err := waitFor(ctx, "the Server to be deleted", 10*time.Minute, func(ctx context.Context) (bool, error) {
		resp, err := s.api.GetServer(ctx, connect.NewRequest(&phronv1.GetServerRequest{ServerId: s.serverID}))
		if err != nil {
			if client.IsNotFound(err) {
				return true, nil
			}
			return false, err
		}
		return resp.Msg.GetServer().GetState() == phronv1.ServerState_SERVER_STATE_DELETED, nil
	})
	if err != nil {
		ui.Error(fmt.Sprintf("The temporary Server %s may still exist: %s", s.serverID, err))
	}
	s.serverID = ""
}

// ---- wait for the Server ------------------------------------------------

// stepWaitRunning waits for the Server to be running with a guest that answers.
type stepWaitRunning struct {
	api    client.API
	config *Config
}

func (s *stepWaitRunning) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packersdk.Ui)
	id := state.Get("server_id").(string)
	ui.Say("Waiting for the Server to run...")
	err := waitFor(ctx, "the Server to run", s.config.ServerTimeout, func(ctx context.Context) (bool, error) {
		resp, err := s.api.GetServer(ctx, connect.NewRequest(&phronv1.GetServerRequest{ServerId: id}))
		if err != nil {
			return false, client.Describe("could not read the Server", err)
		}
		srv := resp.Msg.GetServer()
		state.Put("server", srv)
		switch srv.GetState() {
		case phronv1.ServerState_SERVER_STATE_FAILED:
			return false, fmt.Errorf("the Server failed to build")
		case phronv1.ServerState_SERVER_STATE_DELETING, phronv1.ServerState_SERVER_STATE_DELETED:
			return false, fmt.Errorf("the Server was deleted while the build waited for it")
		case phronv1.ServerState_SERVER_STATE_RUNNING:
			return srv.GetPower() == phronv1.ServerPower_SERVER_POWER_RUNNING && srv.GetSshAddress() != "", nil
		}
		return false, nil
	})
	if err != nil {
		return halt(state, ui, err)
	}
	srv := state.Get("server").(*phronv1.Server)
	ui.Say(fmt.Sprintf("The Server is running at %s.", srv.GetSshAddress()))
	state.Put("generated_data", map[string]interface{}{
		"ServerID":      srv.GetId(),
		"ServerAddress": srv.GetSshAddress(),
		"LoginUser":     state.Get("login_user").(string),
	})
	return multistep.ActionContinue
}

func (s *stepWaitRunning) Cleanup(multistep.StateBag) {}

// ---- the tunnel ----------------------------------------------------------

// stepTunnel starts a SOCKS5 proxy on the loopback interface that sends every
// connection of the SSH communicator into the API's tunnel to the Server, so
// SSH works from a machine with no IPv6 path to the Server.
type stepTunnel struct {
	client *client.Client
	config *Config
	server *socks.Server
}

func (s *stepTunnel) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packersdk.Ui)
	c := s.config
	if c.Comm.Type != "ssh" || c.SSHDirect {
		return multistep.ActionContinue
	}
	if c.Comm.SSHProxyHost != "" || c.Comm.SSHBastionHost != "" {
		ui.Say("A proxy or bastion is configured; the Phron tunnel is not used.")
		return multistep.ActionContinue
	}
	id := state.Get("server_id").(string)
	srv, err := socks.Listen(func(ctx context.Context, host string, port int) (net.Conn, error) {
		return s.client.DialTunnel(ctx, id, port)
	})
	if err != nil {
		return halt(state, ui, fmt.Errorf("could not start the local proxy for the tunnel: %w", err))
	}
	s.server = srv
	host, port := srv.Addr()
	c.Comm.SSHProxyHost, c.Comm.SSHProxyPort = host, port
	ui.Say("SSH goes through the Phron API's tunnel.")
	return multistep.ActionContinue
}

func (s *stepTunnel) Cleanup(state multistep.StateBag) {
	if s.server != nil {
		_ = s.server.Close()
		s.server = nil
		s.config.Comm.SSHProxyHost, s.config.Comm.SSHProxyPort = "", 0
	}
}

// ---- stop ----------------------------------------------------------------

// stepStopServer stops the Server so the disk is quiet for the disk backup.
type stepStopServer struct {
	api    client.API
	config *Config
}

func (s *stepStopServer) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packersdk.Ui)
	id := state.Get("server_id").(string)

	stopped := func(ctx context.Context) (bool, error) {
		resp, err := s.api.GetServer(ctx, connect.NewRequest(&phronv1.GetServerRequest{ServerId: id}))
		if err != nil {
			return false, client.Describe("could not read the Server", err)
		}
		srv := resp.Msg.GetServer()
		if srv.GetState() == phronv1.ServerState_SERVER_STATE_FAILED || srv.GetState() == phronv1.ServerState_SERVER_STATE_DELETED {
			return false, fmt.Errorf("the Server is %s", srv.GetState())
		}
		return srv.GetState() == phronv1.ServerState_SERVER_STATE_STOPPED && srv.GetPower() == phronv1.ServerPower_SERVER_POWER_STOPPED, nil
	}
	if done, err := stopped(ctx); err != nil {
		return halt(state, ui, err)
	} else if done {
		ui.Say("The Server is already stopped.")
		return multistep.ActionContinue
	}

	ui.Say("Stopping the Server...")
	if _, err := s.api.StopServer(ctx, connect.NewRequest(&phronv1.StopServerRequest{ServerId: id})); err != nil {
		return halt(state, ui, client.Describe("could not stop the Server", err))
	}
	err := waitFor(ctx, "the Server to stop", s.config.StopTimeout, stopped)
	if err != nil && ctx.Err() == nil {
		ui.Say("The guest did not shut down in time; powering the Server off...")
		if _, ferr := s.api.StopServer(ctx, connect.NewRequest(&phronv1.StopServerRequest{ServerId: id, Force: true})); ferr != nil {
			return halt(state, ui, client.Describe("could not power the Server off", ferr))
		}
		err = waitFor(ctx, "the Server to stop", s.config.StopTimeout, stopped)
	}
	if err != nil {
		return halt(state, ui, err)
	}
	return multistep.ActionContinue
}

func (s *stepStopServer) Cleanup(multistep.StateBag) {}

// ---- Disk backup --------------------------------------------------------

// stepDiskBackup takes the disk backup the Custom Operating System is made from.
type stepDiskBackup struct {
	api          client.API
	config       *Config
	serverID     string
	diskBackupID string
}

func (s *stepDiskBackup) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packersdk.Ui)
	s.serverID = state.Get("server_id").(string)
	ui.Say("Taking an on-demand disk backup of the Server's disk...")
	resp, err := s.api.CreateServerDiskBackup(ctx, connect.NewRequest(&phronv1.CreateServerDiskBackupRequest{
		ServerId:  s.serverID,
		Name:      s.config.DiskBackupName,
		RequestId: uuid.TimeOrderedUUID(),
	}))
	if err != nil {
		return halt(state, ui, client.Describe("could not take the disk backup", err))
	}
	s.diskBackupID = resp.Msg.GetDiskBackup().GetId()
	state.Put("disk_backup_id", s.diskBackupID)

	err = waitFor(ctx, "the disk backup", s.config.DiskBackupTimeout, func(ctx context.Context) (bool, error) {
		resp, err := s.api.ListServerDiskBackups(ctx, connect.NewRequest(&phronv1.ListServerDiskBackupsRequest{ServerId: s.serverID}))
		if err != nil {
			return false, client.Describe("could not read the disk backups", err)
		}
		for _, b := range resp.Msg.GetDiskBackups() {
			if b.GetId() != s.diskBackupID {
				continue
			}
			switch b.GetState() {
			case phronv1.ServerDiskBackupState_SERVER_DISK_BACKUP_STATE_READY:
				return true, nil
			case phronv1.ServerDiskBackupState_SERVER_DISK_BACKUP_STATE_FAILED:
				if why := b.GetFailureReason(); why != "" {
					return false, fmt.Errorf("the disk backup failed: %s", why)
				}
				return false, fmt.Errorf("the disk backup failed")
			}
			return false, nil
		}
		return false, fmt.Errorf("the disk backup %s is gone", s.diskBackupID)
	})
	if err != nil {
		return halt(state, ui, err)
	}
	ui.Say("The disk backup is ready.")
	return multistep.ActionContinue
}

// Cleanup deletes the disk backup unless keep_disk_backup is set. It runs before the
// Server's own cleanup and after the Custom Operating System's, which no
// longer needs it once it is ready (it holds its own copy of the disk).
func (s *stepDiskBackup) Cleanup(state multistep.StateBag) {
	if s.diskBackupID == "" || s.config.KeepDiskBackup {
		return
	}
	ui := state.Get("ui").(packersdk.Ui)
	ctx, cancel := cleanupContext()
	defer cancel()
	ui.Say("Deleting the disk backup...")
	_, err := s.api.DeleteServerDiskBackup(ctx, connect.NewRequest(&phronv1.DeleteServerDiskBackupRequest{
		ServerId:     s.serverID,
		DiskBackupId: s.diskBackupID,
	}))
	if err != nil && !client.IsNotFound(err) {
		ui.Error(client.Describe("could not delete the disk backup "+s.diskBackupID, err).Error())
	}
	s.diskBackupID = ""
}

// ---- Custom Operating System ---------------------------------------------

// stepCreateCustomOS saves the disk backup as a Custom Operating System and waits
// for the import. An unfinished one is deleted when the build fails.
type stepCreateCustomOS struct {
	api    client.API
	config *Config
	osID   string
}

func (s *stepCreateCustomOS) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packersdk.Ui)
	c := s.config
	req := &phronv1.CreateCustomOperatingSystemRequest{
		RequestId:   uuid.TimeOrderedUUID(),
		Name:        c.CustomOperatingSystemName,
		Description: c.CustomOperatingSystemDescription,
		WorkspaceId: c.WorkspaceID,
		Source: &phronv1.CreateCustomOperatingSystemRequest_DiskBackup{
			DiskBackup: &phronv1.CustomOperatingSystemDiskBackupSource{
				ServerId:     state.Get("server_id").(string),
				DiskBackupId: state.Get("disk_backup_id").(string),
			},
		},
		CloudInit: !c.DisableCloudInit,
	}
	// The saved disk boots the way the temporary Server did: a system installed for UEFI
	// does not start under BIOS.
	if srv, ok := state.Get("server").(*phronv1.Server); ok {
		req.Firmware = srv.GetFirmware()
		req.Tpm = srv.GetTpm()
	}
	if req.CloudInit {
		req.LoginUser = state.Get("login_user").(string)
	}
	ui.Say(fmt.Sprintf("Saving the disk backup as the Custom Operating System %q...", c.CustomOperatingSystemName))
	resp, err := s.api.CreateCustomOperatingSystem(ctx, connect.NewRequest(req))
	if err != nil {
		return halt(state, ui, client.Describe("could not create the Custom Operating System", err))
	}
	s.osID = resp.Msg.GetCustomOperatingSystem().GetId()
	state.Put("custom_os_id", s.osID)

	var final *phronv1.CustomOperatingSystem
	err = waitFor(ctx, "the Custom Operating System to be ready", c.ImportTimeout, func(ctx context.Context) (bool, error) {
		resp, err := s.api.GetCustomOperatingSystem(ctx, connect.NewRequest(&phronv1.GetCustomOperatingSystemRequest{CustomOperatingSystemId: s.osID}))
		if err != nil {
			return false, client.Describe("could not read the Custom Operating System", err)
		}
		cos := resp.Msg.GetCustomOperatingSystem()
		switch cos.GetState() {
		case phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_READY:
			final = cos
			return true, nil
		case phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_FAILED:
			return false, fmt.Errorf("the import failed: %s", cos.GetFailureReason())
		}
		return false, nil
	})
	if err != nil {
		return halt(state, ui, err)
	}
	state.Put("custom_os_name", final.GetName())
	state.Put("custom_os_location", final.GetLocation())
	ui.Say(fmt.Sprintf("The Custom Operating System %s is ready.", s.osID))
	return multistep.ActionContinue
}

func (s *stepCreateCustomOS) Cleanup(state multistep.StateBag) {
	if s.osID == "" {
		return
	}
	_, failed := state.GetOk("error")
	_, cancelled := state.GetOk(multistep.StateCancelled)
	_, halted := state.GetOk(multistep.StateHalted)
	if !failed && !cancelled && !halted {
		return
	}
	ui := state.Get("ui").(packersdk.Ui)
	ctx, cancel := cleanupContext()
	defer cancel()
	ui.Say("Deleting the unfinished Custom Operating System...")
	_, err := s.api.DeleteCustomOperatingSystem(ctx, connect.NewRequest(&phronv1.DeleteCustomOperatingSystemRequest{CustomOperatingSystemId: s.osID}))
	if err != nil && !client.IsNotFound(err) {
		ui.Error(client.Describe("could not delete the Custom Operating System "+s.osID, err).Error())
	}
	s.osID = ""
}
