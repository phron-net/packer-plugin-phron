package customos

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	phronv1 "github.com/phron-net/api/gen/zonhoren/phron/v1"

	"github.com/phron-net/packer-plugin-phron/internal/client"
)

type fakeAPI struct {
	client.API
	list []*phronv1.CustomOperatingSystem
}

func (f *fakeAPI) ListCustomOperatingSystems(context.Context, *connect.Request[phronv1.ListCustomOperatingSystemsRequest]) (*connect.Response[phronv1.ListCustomOperatingSystemsResponse], error) {
	return connect.NewResponse(&phronv1.ListCustomOperatingSystemsResponse{CustomOperatingSystems: f.list}), nil
}

func (f *fakeAPI) GetCustomOperatingSystem(_ context.Context, r *connect.Request[phronv1.GetCustomOperatingSystemRequest]) (*connect.Response[phronv1.GetCustomOperatingSystemResponse], error) {
	for _, c := range f.list {
		if c.GetId() == r.Msg.GetCustomOperatingSystemId() {
			return connect.NewResponse(&phronv1.GetCustomOperatingSystemResponse{CustomOperatingSystem: c}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, nil)
}

func TestNameReturnsTheNewestReadyOne(t *testing.T) {
	ready := phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_READY
	importing := phronv1.CustomOperatingSystemState_CUSTOM_OPERATING_SYSTEM_STATE_IMPORTING
	api := &fakeAPI{list: []*phronv1.CustomOperatingSystem{
		{Id: "new-importing", Name: "golden", State: importing},
		{Id: "ready-newer", Name: "golden", State: ready},
		{Id: "ready-older", Name: "golden", State: ready},
		{Id: "other", Name: "other", State: ready},
	}}
	d := &Datasource{config: Config{Name: "golden"}, api: api}
	got, err := d.find(context.Background(), api)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetId() != "ready-newer" {
		t.Fatalf("got %s", got.GetId())
	}
}

func TestByIDAndUnknownName(t *testing.T) {
	api := &fakeAPI{list: []*phronv1.CustomOperatingSystem{{Id: "a", Name: "x"}}}
	d := &Datasource{config: Config{ID: "a"}, api: api}
	if got, err := d.find(context.Background(), api); err != nil || got.GetName() != "x" {
		t.Fatalf("got %v, %v", got, err)
	}
	d = &Datasource{config: Config{Name: "nope"}, api: api}
	if _, err := d.find(context.Background(), api); err == nil {
		t.Fatal("an unknown name must be an error")
	}
}

func TestConfigureNeedsExactlyOneOfIDAndName(t *testing.T) {
	d := &Datasource{api: &fakeAPI{}}
	if err := d.Configure(map[string]interface{}{}); err == nil {
		t.Fatal("neither id nor name must be refused")
	}
	d = &Datasource{api: &fakeAPI{}}
	if err := d.Configure(map[string]interface{}{"id": "a", "name": "b"}); err == nil {
		t.Fatal("both must be refused")
	}
	d = &Datasource{api: &fakeAPI{}}
	if err := d.Configure(map[string]interface{}{"name": "b"}); err != nil {
		t.Fatal(err)
	}
}
