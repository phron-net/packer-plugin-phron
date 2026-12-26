package phron

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"

	phronv1 "github.com/phron-net/api/gen/zonhoren/phron/v1"

	"github.com/phron-net/packer-plugin-phron/internal/client"
)

// fakeAPI is an in-memory ServerService for the calls the builder makes.
type fakeAPI struct {
	client.API

	mu    sync.Mutex
	calls []string

	createServer *phronv1.CreateServerRequest
	createOS     *phronv1.CreateCustomOperatingSystemRequest
	sshKey       *phronv1.CreateSshKeyRequest

	stopped      bool
	deleted      bool
	osGets       int
	importFails  bool
	firmware     phronv1.ServerFirmware
	tpm          bool
	sourceStates map[string]phronv1.CustomOperatingSystemState
}

func (f *fakeAPI) note(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
}

func (f *fakeAPI) called(name string) bool { return f.indexOf(name) >= 0 }

func (f *fakeAPI) indexOf(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, c := range f.calls {
		if c == name {
			return i
		}
	}
	return -1
}

func (f *fakeAPI) ListOperatingSystems(context.Context, *connect.Request[phronv1.ListOperatingSystemsRequest]) (*connect.Response[phronv1.ListOperatingSystemsResponse], error) {
	f.note("ListOperatingSystems")
	return connect.NewResponse(&phronv1.ListOperatingSystemsResponse{OperatingSystems: []*phronv1.OperatingSystem{
		{Id: "debian-13", DisplayName: "Debian 13", MinDiskGib: 10, LoginUser: "debian"},
	}}), nil
}

func (f *fakeAPI) CreateSshKey(_ context.Context, r *connect.Request[phronv1.CreateSshKeyRequest]) (*connect.Response[phronv1.CreateSshKeyResponse], error) {
	f.note("CreateSshKey")
	f.sshKey = r.Msg
	return connect.NewResponse(&phronv1.CreateSshKeyResponse{SshKey: &phronv1.SshKey{Id: "key-1"}}), nil
}

func (f *fakeAPI) DeleteSshKey(_ context.Context, r *connect.Request[phronv1.DeleteSshKeyRequest]) (*connect.Response[phronv1.DeleteSshKeyResponse], error) {
	f.note("DeleteSshKey")
	return connect.NewResponse(&phronv1.DeleteSshKeyResponse{SshKeyId: r.Msg.GetSshKeyId()}), nil
}

func (f *fakeAPI) CreateServer(_ context.Context, r *connect.Request[phronv1.CreateServerRequest]) (*connect.Response[phronv1.CreateServerResponse], error) {
	f.note("CreateServer")
	f.createServer = r.Msg
	return connect.NewResponse(&phronv1.CreateServerResponse{Server: &phronv1.Server{Id: "srv-1", State: phronv1.ServerState_SERVER_STATE_REQUESTED}}), nil
}

func (f *fakeAPI) GetServer(_ context.Context, r *connect.Request[phronv1.GetServerRequest]) (*connect.Response[phronv1.GetServerResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleted {
		return nil, connect.NewError(connect.CodeNotFound, nil)
	}
	srv := &phronv1.Server{
		Id:         "srv-1",
		State:      phronv1.ServerState_SERVER_STATE_RUNNING,
		Power:      phronv1.ServerPower_SERVER_POWER_RUNNING,
		SshAddress: "2001:db8::10",
		Firmware:   f.firmware,
		Tpm:        f.tpm,
	}
	if f.stopped {
		srv.State = phronv1.ServerState_SERVER_STATE_STOPPED
		srv.Power = phronv1.ServerPower_SERVER_POWER_STOPPED
	}
	return connect.NewResponse(&phronv1.GetServerResponse{Server: srv}), nil
}

func (f *fakeAPI) StopServer(context.Context, *connect.Request[phronv1.StopServerRequest]) (*connect.Response[phronv1.StopServerResponse], error) {
	f.note("StopServer")
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
	return connect.NewResponse(&phronv1.StopServerResponse{}), nil
}

func (f *fakeAPI) DeleteServer(context.Context, *connect.Request[phronv1.DeleteServerRequest]) (*connect.Response[phronv1.DeleteServerResponse], error) {
	f.note("DeleteServer")
	f.mu.Lock()
	f.deleted = true
	f.mu.Unlock()
	return connect.NewResponse(&phronv1.DeleteServerResponse{}), nil
}

func (f *fakeAPI) CreateServerDiskBackup(_ context.Context, req *connect.Request[phronv1.CreateServerDiskBackupRequest]) (*connect.Response[phronv1.CreateServerDiskBackupResponse], error) {
	f.note("CreateServerDiskBackup")
	if req.Msg.GetRequestId() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("no request_id"))
	}
	return connect.NewResponse(&phronv1.CreateServerDiskBackupResponse{DiskBackup: &phronv1.ServerDiskBackup{Id: "snap-1"}}), nil
}

func (f *fakeAPI) ListServerDiskBackups(context.Context, *connect.Request[phronv1.ListServerDiskBackupsRequest]) (*connect.Response[phronv1.ListServerDiskBackupsResponse], error) {
	return connect.NewResponse(&phronv1.ListServerDiskBackupsResponse{DiskBackups: []*phronv1.ServerDiskBackup{
		{Id: "snap-1", State: phronv1.ServerDiskBackupState_SERVER_DISK_BACKUP_STATE_READY},
	}}), nil
}

func (f *fakeAPI) DeleteServerDiskBackup(context.Context, *connect.Request[phronv1.DeleteServerDiskBackupRequest]) (*connect.Response[phronv1.DeleteServerDiskBackupResponse], error) {
	f.note("DeleteServerDiskBackup")
	return connect.NewResponse(&phronv1.DeleteServerDiskBackupResponse{}), nil
}

func (f *fakeAPI) CreateCustomOperatingSystem(_ context.Context, r *connect.Request[phronv1.CreateCustomOperatingSystemRequest]) (*connect.Response[phronv1.CreateCustomOperatingSystemResponse], error) {
	f.note("CreateCustomOperatingSystem")
	f.createOS = r.Msg
	return connect.NewResponse(&phronv1.CreateCustomOperatingSystemResponse{CustomOperatingSystem: &phronv1.CustomOperatingSystem{Id: "cos-1"}}), nil
}

func (f *fakeAPI) GetCustomOperatingSystem(_ context.Context, r *connect.Request[phronv1.GetCustomOperatingSystemRequest]) (*connect.Response[phronv1.GetCustomOperatingSystemResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if st, ok := f.sourceStates[r.Msg.GetCustomOperatingSystemId()]; ok {
		return connect.NewResponse(&phronv1.GetCustomOperatingSystemResponse{CustomOperatingSystem: &phronv1.CustomOperatingSystem{
			Id: r.Msg.GetCustomOperatingSystemId(), Name: "base", State: st, Location: "fsn1", CloudInit: true, LoginUser: "ops", MinDiskGib: 8,
		}}), nil
	}
	f.osGets++
	cos := &phronv1.CustomOperatingSystem{Id: "cos-1", Name: "golden", Location: "fsn1", State: phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_IMPORTING}
	if f.osGets >= 2 {
		cos.State = phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_READY
		if f.importFails {
			cos.State = phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_FAILED
			cos.FailureReason = "The disk could not be read."
		}
	}
	return connect.NewResponse(&phronv1.GetCustomOperatingSystemResponse{CustomOperatingSystem: cos}), nil
}

func (f *fakeAPI) DeleteCustomOperatingSystem(context.Context, *connect.Request[phronv1.DeleteCustomOperatingSystemRequest]) (*connect.Response[phronv1.DeleteCustomOperatingSystemResponse], error) {
	f.note("DeleteCustomOperatingSystem")
	return connect.NewResponse(&phronv1.DeleteCustomOperatingSystemResponse{}), nil
}

func TestTheTemporaryKeyServerAndImageShareTheWorkspace(t *testing.T) {
	api := &fakeAPI{}
	raw := baseConfig()
	raw["workspace_id"] = "ws-1"
	b := newBuilder(t, api, raw)
	if _, err := b.Run(context.Background(), packersdk.TestUi(t), &packersdk.MockHook{}); err != nil {
		t.Fatal(err)
	}
	if got := api.sshKey.GetWorkspaceId(); got != "ws-1" {
		t.Errorf("ssh key workspace = %q", got)
	}
	if got := api.createServer.GetWorkspaceId(); got != "ws-1" {
		t.Errorf("server workspace = %q", got)
	}
	if got := api.createOS.GetWorkspaceId(); got != "ws-1" {
		t.Errorf("custom operating system workspace = %q", got)
	}
}

func baseConfig() map[string]interface{} {
	return map[string]interface{}{
		"communicator":                 "none",
		"client_id":                    "id",
		"client_secret":                "secret",
		"source_operating_system_id":   "debian-13",
		"location":                     "fsn1",
		"vcpus":                        2,
		"memory_gib":                   4,
		"disk_gib":                     20,
		"custom_operating_system_name": "golden",
		"user_data":                    "#cloud-config\nruncmd: [\"echo hi\"]\n",
	}
}

func newBuilder(t *testing.T, api *fakeAPI, raw map[string]interface{}) *Builder {
	t.Helper()
	pollInterval = time.Millisecond
	b := &Builder{client: &client.Client{API: api}}
	if _, _, err := b.Prepare(raw); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	return b
}

func TestPrepareDefaultsAndRequiredFields(t *testing.T) {
	var b Builder
	if _, _, err := b.Prepare(map[string]interface{}{"communicator": "none"}); err == nil {
		t.Fatal("an empty configuration must be refused")
	}

	b = Builder{}
	gen, _, err := b.Prepare(baseConfig())
	if err != nil {
		t.Fatal(err)
	}
	if len(gen) != 3 {
		t.Fatalf("generated variables = %v", gen)
	}
	c := b.config
	if c.Tier != "shared" || !c.autoUser || c.ServerTimeout != 15*time.Minute || c.DiskBackupName != "golden" {
		t.Fatalf("defaults not applied: %+v", c)
	}
}

func TestUserDataFileIsNotInterpolated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user-data")
	content := "#cloud-config\nruncmd: [\"echo {{ v1.local_hostname }}\"]\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	raw := baseConfig()
	delete(raw, "user_data")
	raw["user_data_file"] = path
	var b Builder
	if _, _, err := b.Prepare(raw); err != nil {
		t.Fatal(err)
	}
	if b.config.UserData != content {
		t.Fatalf("user data = %q", b.config.UserData)
	}
	raw["user_data"] = "#cloud-config\n"
	b = Builder{}
	if _, _, err := b.Prepare(raw); err == nil {
		t.Fatal("user_data with user_data_file must be refused")
	}
}

func TestPrepareRefusesBothSourcesAndNoSource(t *testing.T) {
	raw := baseConfig()
	raw["source_custom_operating_system_id"] = "cos-0"
	var b Builder
	if _, _, err := b.Prepare(raw); err == nil {
		t.Fatal("two sources must be refused")
	}
	raw = baseConfig()
	delete(raw, "source_operating_system_id")
	b = Builder{}
	if _, _, err := b.Prepare(raw); err == nil {
		t.Fatal("no source must be refused")
	}
}

func TestPrepareReadsTheSecretFromTheEnvironment(t *testing.T) {
	t.Setenv("PHRON_CLIENT_ID", "env-id")
	t.Setenv("PHRON_CLIENT_SECRET", "env-secret")
	raw := baseConfig()
	delete(raw, "client_id")
	delete(raw, "client_secret")
	var b Builder
	if _, _, err := b.Prepare(raw); err != nil {
		t.Fatal(err)
	}
	if b.config.ClientID != "env-id" || b.config.ClientSecret != "env-secret" {
		t.Fatalf("env not used: %+v", b.config)
	}
}

func TestBuildCreatesTheCustomOperatingSystemAndCleansUp(t *testing.T) {
	api := &fakeAPI{}
	b := newBuilder(t, api, baseConfig())
	art, err := b.Run(context.Background(), packersdk.TestUi(t), &packersdk.MockHook{})
	if err != nil {
		t.Fatal(err)
	}
	if art.Id() != "cos-1" || art.BuilderId() != BuilderID {
		t.Fatalf("artifact = %s %s", art.Id(), art.BuilderId())
	}

	if api.sshKey == nil || !strings.HasPrefix(api.sshKey.GetName(), "packer-") || api.sshKey.GetPublicKey() == "" {
		t.Fatalf("ssh key request = %+v", api.sshKey)
	}
	cs := api.createServer
	if cs.GetOperatingSystemId() != "debian-13" || cs.GetLocation() != "fsn1" || cs.GetSize().GetDiskGib() != 20 ||
		cs.GetSize().GetTier() != phronv1.ServerTier_SERVER_TIER_SHARED || len(cs.GetSshKeyIds()) != 1 || cs.GetSshKeyIds()[0] != "key-1" ||
		cs.GetRequestId() == "" || !strings.HasPrefix(cs.GetUserData(), "#cloud-config") {
		t.Fatalf("create server request = %+v", cs)
	}
	co := api.createOS
	if co.GetName() != "golden" || !co.GetCloudInit() || co.GetLoginUser() != "debian" ||
		co.GetDiskBackup().GetServerId() != "srv-1" || co.GetDiskBackup().GetDiskBackupId() != "snap-1" {
		t.Fatalf("create custom os request = %+v", co)
	}

	for _, name := range []string{"StopServer", "DeleteServerDiskBackup", "DeleteServer", "DeleteSshKey"} {
		if !api.called(name) {
			t.Errorf("%s was not called", name)
		}
	}
	if api.called("DeleteCustomOperatingSystem") {
		t.Error("a finished Custom Operating System must be kept")
	}
	if api.indexOf("DeleteServerDiskBackup") > api.indexOf("DeleteServer") {
		t.Error("the disk backup must go before the Server")
	}
	if api.indexOf("DeleteServer") > api.indexOf("DeleteSshKey") {
		t.Error("the key must go after the Server")
	}
}

// The saved image takes the firmware and TPM of the temporary Server, which the source may have set.
func TestTheBuiltImageKeepsTheServersFirmwareAndTpm(t *testing.T) {
	api := &fakeAPI{firmware: phronv1.ServerFirmware_SERVER_FIRMWARE_UEFI_SECURE, tpm: true, sourceStates: map[string]phronv1.CustomOperatingSystemState{
		"cos-0": phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_READY,
	}}
	raw := baseConfig()
	delete(raw, "source_operating_system_id")
	raw["source_custom_operating_system_id"] = "cos-0"
	raw["firmware"] = "uefi_secure"
	raw["tpm"] = true
	b := newBuilder(t, api, raw)
	if _, err := b.Run(context.Background(), packersdk.TestUi(t), &packersdk.MockHook{}); err != nil {
		t.Fatal(err)
	}
	cs := api.createServer
	if cs.GetFirmware() != phronv1.ServerFirmware_SERVER_FIRMWARE_UEFI_SECURE || cs.Tpm == nil || !cs.GetTpm() {
		t.Fatalf("create server request = %+v", cs)
	}
	co := api.createOS
	if co.GetFirmware() != phronv1.ServerFirmware_SERVER_FIRMWARE_UEFI_SECURE || !co.GetTpm() {
		t.Fatalf("create custom os request = %+v", co)
	}
}

func TestFirmwareNeedsACustomSource(t *testing.T) {
	raw := baseConfig()
	raw["firmware"] = "uefi"
	var b Builder
	if _, _, err := b.Prepare(raw); err == nil {
		t.Fatal("firmware with a platform Operating System must be refused")
	}
}

func TestKeepDiskBackupKeepsIt(t *testing.T) {
	api := &fakeAPI{}
	raw := baseConfig()
	raw["keep_disk_backup"] = true
	b := newBuilder(t, api, raw)
	if _, err := b.Run(context.Background(), packersdk.TestUi(t), &packersdk.MockHook{}); err != nil {
		t.Fatal(err)
	}
	if api.called("DeleteServerDiskBackup") {
		t.Error("keep_disk_backup must keep the disk backup")
	}
}

func TestAFailedImportDeletesEverythingTemporaryAndTheRecord(t *testing.T) {
	api := &fakeAPI{importFails: true}
	b := newBuilder(t, api, baseConfig())
	_, err := b.Run(context.Background(), packersdk.TestUi(t), &packersdk.MockHook{})
	if err == nil || !strings.Contains(err.Error(), "The disk could not be read.") {
		t.Fatalf("err = %v", err)
	}
	for _, name := range []string{"DeleteCustomOperatingSystem", "DeleteServerDiskBackup", "DeleteServer", "DeleteSshKey"} {
		if !api.called(name) {
			t.Errorf("%s was not called after a failed import", name)
		}
	}
}

func TestACancelledBuildCleansUp(t *testing.T) {
	api := &fakeAPI{}
	b := newBuilder(t, api, baseConfig())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.Run(ctx, packersdk.TestUi(t), &packersdk.MockHook{}); err == nil {
		t.Fatal("a cancelled build must fail")
	}
	if api.called("CreateServer") && !api.called("DeleteServer") {
		t.Error("a Server that was created must be deleted")
	}
}

func TestSourceCustomOperatingSystemMustBeReadyAndGivesTheLoginUser(t *testing.T) {
	api := &fakeAPI{sourceStates: map[string]phronv1.CustomOperatingSystemState{
		"cos-ready":     phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_READY,
		"cos-importing": phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_IMPORTING,
	}}
	raw := baseConfig()
	delete(raw, "source_operating_system_id")
	delete(raw, "location")
	raw["source_custom_operating_system_id"] = "cos-importing"
	b := newBuilder(t, api, raw)
	if _, err := b.Run(context.Background(), packersdk.TestUi(t), &packersdk.MockHook{}); err == nil {
		t.Fatal("a source that is still importing must be refused")
	}
	if api.called("CreateServer") {
		t.Fatal("no Server for a refused source")
	}

	api = &fakeAPI{sourceStates: api.sourceStates}
	raw["source_custom_operating_system_id"] = "cos-ready"
	b = newBuilder(t, api, raw)
	if _, err := b.Run(context.Background(), packersdk.TestUi(t), &packersdk.MockHook{}); err != nil {
		t.Fatal(err)
	}
	if api.createServer.GetCustomOperatingSystemId() != "cos-ready" || api.createServer.GetOperatingSystemId() != "" || api.createServer.GetLocation() != "fsn1" {
		t.Fatalf("create server request = %+v", api.createServer)
	}
	if api.createOS.GetLoginUser() != "ops" {
		t.Fatalf("login user = %q", api.createOS.GetLoginUser())
	}
}

func TestTooSmallADiskIsRefusedBeforeAnythingIsCreated(t *testing.T) {
	api := &fakeAPI{}
	raw := baseConfig()
	raw["disk_gib"] = 5
	b := newBuilder(t, api, raw)
	if _, err := b.Run(context.Background(), packersdk.TestUi(t), &packersdk.MockHook{}); err == nil {
		t.Fatal("a disk below the system's minimum must be refused")
	}
	if api.called("CreateSshKey") || api.called("CreateServer") {
		t.Fatal("nothing may be created")
	}
}

func TestUnknownOperatingSystemListsTheAvailableOnes(t *testing.T) {
	api := &fakeAPI{}
	raw := baseConfig()
	raw["source_operating_system_id"] = "plan9"
	b := newBuilder(t, api, raw)
	_, err := b.Run(context.Background(), packersdk.TestUi(t), &packersdk.MockHook{})
	if err == nil || !strings.Contains(err.Error(), "debian-13") {
		t.Fatalf("err = %v", err)
	}
}
