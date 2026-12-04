package provider

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/kcorehypervisor/terraform-provider-kcore/api/controller"
)

func TestStorageBackendTypeToString(t *testing.T) {
	cases := []struct {
		in   pb.StorageBackendType
		want string
	}{
		{pb.StorageBackendType_STORAGE_BACKEND_TYPE_FILESYSTEM, "filesystem"},
		{pb.StorageBackendType_STORAGE_BACKEND_TYPE_LVM, "lvm"},
		{pb.StorageBackendType_STORAGE_BACKEND_TYPE_ZFS, "zfs"},
		{pb.StorageBackendType_STORAGE_BACKEND_TYPE_CEPH, "ceph"},
		{pb.StorageBackendType_STORAGE_BACKEND_TYPE_UNSPECIFIED, ""},
	}
	for _, tc := range cases {
		if got := storageBackendTypeToString(tc.in); got != tc.want {
			t.Errorf("storageBackendTypeToString(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResourceNodeSchemaMutability(t *testing.T) {
	r := resourceNode()
	if r.UpdateContext == nil {
		t.Fatal("kcore_node should have UpdateContext for in-place mutable updates")
	}

	mutable := []string{"dc_id", "management", "ssh", "network"}
	for _, name := range mutable {
		attr, ok := r.Schema[name]
		if !ok {
			t.Fatalf("missing schema attribute %q", name)
		}
		if attr.ForceNew {
			t.Errorf("attribute %q should be mutable (ForceNew = false)", name)
		}
	}

	immutable := []string{"hostname", "os_disk", "data_disk", "storage_backend", "bootstrap", "run_controller", "join_controller"}
	for _, name := range immutable {
		attr, ok := r.Schema[name]
		if !ok {
			t.Fatalf("missing schema attribute %q", name)
		}
		if !attr.ForceNew {
			t.Errorf("attribute %q should be immutable (ForceNew = true)", name)
		}
	}
}

func TestBuildNodeManagementConfig(t *testing.T) {
	r := resourceNode()

	empty := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{
		"address":   "10.0.0.10:9091",
		"os_disk":   "/dev/nvme0n1",
		"certs_dir": "/tmp/certs",
	})
	if cfg := buildNodeManagementConfig(empty); cfg != nil {
		t.Fatalf("expected nil management config when blocks are unset, got %+v", cfg)
	}

	d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{
		"address":   "57.128.232.65:9091",
		"os_disk":   "/dev/nvme0n1",
		"certs_dir": "/tmp/certs",
		"management": []interface{}{
			map[string]interface{}{
				"address": "57.128.232.65",
			},
		},
		"ssh": []interface{}{
			map[string]interface{}{
				"listen_addresses":        []interface{}{"57.128.232.65", "10.10.5.2"},
				"authorized_keys":         []interface{}{"ssh-ed25519 AAAA admin@laptop"},
				"password_authentication": false,
			},
		},
		"network": []interface{}{
			map[string]interface{}{
				"interfaces": []interface{}{
					map[string]interface{}{
						"name":      "enp2s0f1np1",
						"addresses": []interface{}{"10.10.5.2/24"},
					},
				},
			},
		},
	})

	cfg := buildNodeManagementConfig(d)
	if cfg == nil {
		t.Fatal("expected non-nil management config")
	}
	if cfg.ManagementAddress != "57.128.232.65" {
		t.Errorf("ManagementAddress = %q, want 57.128.232.65", cfg.ManagementAddress)
	}
	if len(cfg.SshListenAddresses) != 2 || cfg.SshListenAddresses[0] != "57.128.232.65" || cfg.SshListenAddresses[1] != "10.10.5.2" {
		t.Errorf("SshListenAddresses = %v", cfg.SshListenAddresses)
	}
	if len(cfg.SshAuthorizedKeys) != 1 || cfg.SshAuthorizedKeys[0] != "ssh-ed25519 AAAA admin@laptop" {
		t.Errorf("SshAuthorizedKeys = %v", cfg.SshAuthorizedKeys)
	}
	if cfg.SshPasswordAuthentication == nil || *cfg.SshPasswordAuthentication {
		t.Errorf("SshPasswordAuthentication = %v, want false", cfg.SshPasswordAuthentication)
	}
	if len(cfg.Interfaces) != 1 || cfg.Interfaces[0].Name != "enp2s0f1np1" || len(cfg.Interfaces[0].Cidrs) != 1 || cfg.Interfaces[0].Cidrs[0] != "10.10.5.2/24" {
		t.Errorf("Interfaces = %+v", cfg.Interfaces)
	}

	specJSON, err := buildNodeSpecJSON(d)
	if err != nil {
		t.Fatalf("buildNodeSpecJSON error: %v", err)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(specJSON), &parsed); err != nil {
		t.Fatalf("invalid spec JSON: %v", err)
	}
	if parsed["dcId"] != "DC1" {
		t.Errorf("dcId = %v, want DC1", parsed["dcId"])
	}
	mgmtMap, _ := parsed["management"].(map[string]interface{})
	if mgmtMap["address"] != "57.128.232.65" {
		t.Errorf("management.address = %v", mgmtMap["address"])
	}
}

type fakeNodeSpecController struct {
	pb.UnimplementedControllerServer
	planResp  *pb.PlanNodeSpecResponse
	applyResp *pb.ApplyNodeSpecResponse
	planReqs  []*pb.PlanNodeSpecRequest
	applyReqs []*pb.ApplyNodeSpecRequest
}

func (f *fakeNodeSpecController) PlanNodeSpec(_ context.Context, req *pb.PlanNodeSpecRequest) (*pb.PlanNodeSpecResponse, error) {
	f.planReqs = append(f.planReqs, req)
	return f.planResp, nil
}

func (f *fakeNodeSpecController) ApplyNodeSpec(_ context.Context, req *pb.ApplyNodeSpecRequest) (*pb.ApplyNodeSpecResponse, error) {
	f.applyReqs = append(f.applyReqs, req)
	return f.applyResp, nil
}

func newTestNodeControllerClient(t *testing.T, srv *fakeNodeSpecController) *apiClient {
	t.Helper()
	lis := bufconn.Listen(1024 * 1024)
	s := grpc.NewServer()
	pb.RegisterControllerServer(s, srv)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(func() {
		s.Stop()
		_ = lis.Close()
	})
	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial bufconn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &apiClient{conn: conn, controller: pb.NewControllerClient(conn)}
}

func TestResourceNodeUpdate(t *testing.T) {
	r := resourceNode()

	t.Run("applies mutable change", func(t *testing.T) {
		srv := &fakeNodeSpecController{
			planResp: &pb.PlanNodeSpecResponse{
				Action:        pb.ApplyAction_APPLY_ACTION_UPDATED,
				ChangedFields: []string{"dcId"},
				Ok:            true,
			},
			applyResp: &pb.ApplyNodeSpecResponse{
				Action:     pb.ApplyAction_APPLY_ACTION_UPDATED,
				Generation: 2,
				Message:    "queued node config update",
			},
		}
		meta := newTestNodeControllerClient(t, srv)
		d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{
			"address":   "10.0.0.10:9091",
			"os_disk":   "/dev/nvme0n1",
			"certs_dir": "/tmp/certs",
			"dc_id":     "WAW1",
		})
		d.SetId("node-1")

		diags := resourceNodeUpdate(context.Background(), d, meta)
		if diags.HasError() {
			t.Fatalf("unexpected error: %v", diags)
		}
		if len(srv.planReqs) != 1 || len(srv.applyReqs) != 1 {
			t.Fatalf("expected 1 plan and 1 apply call, got %d and %d", len(srv.planReqs), len(srv.applyReqs))
		}
		if d.Get("message") != "queued node config update" {
			t.Errorf("message = %q, want %q", d.Get("message"), "queued node config update")
		}
	})

	t.Run("skips apply when unchanged", func(t *testing.T) {
		srv := &fakeNodeSpecController{
			planResp: &pb.PlanNodeSpecResponse{
				Action: pb.ApplyAction_APPLY_ACTION_UNCHANGED,
				Ok:     true,
			},
		}
		meta := newTestNodeControllerClient(t, srv)
		d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{
			"address":   "10.0.0.10:9091",
			"os_disk":   "/dev/nvme0n1",
			"certs_dir": "/tmp/certs",
		})
		d.SetId("node-1")

		diags := resourceNodeUpdate(context.Background(), d, meta)
		if diags.HasError() {
			t.Fatalf("unexpected error: %v", diags)
		}
		if len(srv.applyReqs) != 0 {
			t.Fatalf("expected 0 apply calls when unchanged, got %d", len(srv.applyReqs))
		}
	})

	t.Run("returns error when plan refuses fields", func(t *testing.T) {
		srv := &fakeNodeSpecController{
			planResp: &pb.PlanNodeSpecResponse{
				Ok:            false,
				RefusedFields: []string{"management.address"},
				Message:       "cannot change management.address on controller node",
			},
		}
		meta := newTestNodeControllerClient(t, srv)
		d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{
			"address":   "10.0.0.10:9091",
			"os_disk":   "/dev/nvme0n1",
			"certs_dir": "/tmp/certs",
		})
		d.SetId("node-1")

		diags := resourceNodeUpdate(context.Background(), d, meta)
		if !diags.HasError() {
			t.Fatal("expected error when plan refuses fields")
		}
		if !strings.Contains(diags[0].Summary, "management.address") {
			t.Errorf("error %q should mention refused field", diags[0].Summary)
		}
		if len(srv.applyReqs) != 0 {
			t.Fatalf("expected 0 apply calls when refused, got %d", len(srv.applyReqs))
		}
	})
}
