package provider

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/kcorehypervisor/terraform-provider-kcore/api/controller"
)

type fakeControllerClient struct {
	pb.ControllerClient
	getWorkloadFn              func(ctx context.Context, in *pb.GetWorkloadRequest, opts ...grpc.CallOption) (*pb.GetWorkloadResponse, error)
	createWorkloadFn           func(ctx context.Context, in *pb.CreateWorkloadRequest, opts ...grpc.CallOption) (*pb.CreateWorkloadResponse, error)
	createRegistryCredentialFn func(ctx context.Context, in *pb.CreateRegistryCredentialRequest, opts ...grpc.CallOption) (*pb.CreateRegistryCredentialResponse, error)
	listRegistryCredentialsFn  func(ctx context.Context, in *pb.ListRegistryCredentialsRequest, opts ...grpc.CallOption) (*pb.ListRegistryCredentialsResponse, error)
}

func (f *fakeControllerClient) GetWorkload(ctx context.Context, in *pb.GetWorkloadRequest, opts ...grpc.CallOption) (*pb.GetWorkloadResponse, error) {
	return f.getWorkloadFn(ctx, in, opts...)
}

func (f *fakeControllerClient) CreateWorkload(ctx context.Context, in *pb.CreateWorkloadRequest, opts ...grpc.CallOption) (*pb.CreateWorkloadResponse, error) {
	return f.createWorkloadFn(ctx, in, opts...)
}

func (f *fakeControllerClient) CreateRegistryCredential(ctx context.Context, in *pb.CreateRegistryCredentialRequest, opts ...grpc.CallOption) (*pb.CreateRegistryCredentialResponse, error) {
	return f.createRegistryCredentialFn(ctx, in, opts...)
}

func (f *fakeControllerClient) ListRegistryCredentials(ctx context.Context, in *pb.ListRegistryCredentialsRequest, opts ...grpc.CallOption) (*pb.ListRegistryCredentialsResponse, error) {
	return f.listRegistryCredentialsFn(ctx, in, opts...)
}

func TestContainerResourceSchema(t *testing.T) {
	r := resourceContainer()
	if err := r.InternalValidate(nil, true); err != nil {
		t.Fatalf("kcore_container schema invalid: %v", err)
	}
	if !r.Schema["env"].Sensitive {
		t.Fatalf("expected kcore_container.env to be Sensitive")
	}
	if r.Schema["image"].ForceNew {
		t.Fatalf("expected kcore_container.image to update in-place (not ForceNew)")
	}
	for _, attr := range []string{"name", "target_node", "target_dc", "node_labels", "network", "anti_affinity"} {
		if !r.Schema[attr].ForceNew {
			t.Errorf("expected kcore_container.%s to be ForceNew", attr)
		}
	}
	if r.Importer == nil {
		t.Fatalf("expected kcore_container to support import")
	}
}

func TestRegistryCredentialResourceSchema(t *testing.T) {
	r := resourceRegistryCredential()
	if err := r.InternalValidate(nil, true); err != nil {
		t.Fatalf("kcore_registry_credential schema invalid: %v", err)
	}
	if !r.Schema["password"].Sensitive {
		t.Fatalf("expected kcore_registry_credential.password to be Sensitive")
	}
	if !r.Schema["password"].WriteOnly {
		t.Fatalf("expected kcore_registry_credential.password to be WriteOnly")
	}
}

func TestBuildContainerCreateRequest(t *testing.T) {
	r := resourceContainer()
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]any{
		"name":                "web-1",
		"image":               "registry.example.com/app:1.2.3",
		"registry_credential": "my-reg",
		"restart_policy":      "on-failure",
		"max_retries":         5,
		"target_node":         "node-01",
		"target_dc":           "dc-east",
		"node_labels":         map[string]any{"tier": "web", "zone": "a"},
		"anti_affinity":       "web-group",
		"network":             "prod-net",
		"ports":               []any{"8080:80", "8443:443"},
		"env":                 map[string]any{"APP_ENV": "prod", "LOG_LEVEL": "info"},
		"command":             []any{"/bin/app", "--serve"},
		"labels":              map[string]any{"team": "platform"},
		"cpus":                2.5,
		"memory_bytes":        1073741824,
		"desired_state":       "stopped",
		"volume": []any{
			map[string]any{
				"name":       "data",
				"mount_path": "/var/lib/app",
				"size_bytes": 10737418240,
				"backend":    "zfs",
			},
		},
	})

	req := buildContainerCreateRequest(d)
	if req.GetKind() != pb.WorkloadKind_WORKLOAD_KIND_CONTAINER {
		t.Fatalf("kind = %v", req.GetKind())
	}
	if req.GetTargetNode() != "node-01" || req.GetTargetDc() != "dc-east" || req.GetAntiAffinity() != "web-group" {
		t.Fatalf("placement = node:%q dc:%q aa:%q", req.GetTargetNode(), req.GetTargetDc(), req.GetAntiAffinity())
	}
	if !reflect.DeepEqual(req.GetNodeLabels(), map[string]string{"tier": "web", "zone": "a"}) {
		t.Fatalf("node_labels = %#v", req.GetNodeLabels())
	}
	spec := req.GetContainerSpec()
	if spec == nil {
		t.Fatal("expected non-nil ContainerSpec")
	}
	if spec.GetName() != "web-1" || spec.GetImage() != "registry.example.com/app:1.2.3" || spec.GetNetwork() != "prod-net" {
		t.Fatalf("basic spec = %+v", spec)
	}
	if spec.GetRegistryCredential() != "my-reg" || spec.GetRestartPolicy() != "on-failure" || spec.GetMaxRetries() != 5 {
		t.Fatalf("restart/cred = %+v", spec)
	}
	if spec.GetDesiredState() != pb.WorkloadDesiredState_WORKLOAD_DESIRED_STATE_STOPPED {
		t.Fatalf("desired_state = %v", spec.GetDesiredState())
	}
	if spec.GetCpus() != 2.5 || spec.GetMemoryBytes() != 1073741824 {
		t.Fatalf("resources = cpus:%v mem:%v", spec.GetCpus(), spec.GetMemoryBytes())
	}
	if !reflect.DeepEqual(spec.GetEnv(), map[string]string{"APP_ENV": "prod", "LOG_LEVEL": "info"}) {
		t.Fatalf("env = %#v", spec.GetEnv())
	}
	if !reflect.DeepEqual(spec.GetLabels(), map[string]string{"team": "platform"}) {
		t.Fatalf("labels = %#v", spec.GetLabels())
	}
	if !reflect.DeepEqual(spec.GetPorts(), []string{"8080:80", "8443:443"}) {
		t.Fatalf("ports = %#v", spec.GetPorts())
	}
	if !reflect.DeepEqual(spec.GetCommand(), []string{"/bin/app", "--serve"}) {
		t.Fatalf("command = %#v", spec.GetCommand())
	}
	if len(spec.GetVolumes()) != 1 {
		t.Fatalf("volumes len = %d", len(spec.GetVolumes()))
	}
	v := spec.GetVolumes()[0]
	if v.GetName() != "data" || v.GetMountPath() != "/var/lib/app" || v.GetSizeBytes() != 10737418240 || v.GetBackend() != "zfs" {
		t.Fatalf("volume[0] = %+v", v)
	}

	// Verify running desired_state mapping as well.
	dRunning := schema.TestResourceDataRaw(t, r.Schema, map[string]any{
		"name":          "web-2",
		"image":         "nginx:alpine",
		"desired_state": "running",
	})
	if got := buildContainerCreateRequest(dRunning).GetContainerSpec().GetDesiredState(); got != pb.WorkloadDesiredState_WORKLOAD_DESIRED_STATE_RUNNING {
		t.Fatalf("running desired_state = %v", got)
	}
}

func TestContainerValidation(t *testing.T) {
	r := resourceContainer()
	volSchema := r.Schema["volume"].Elem.(*schema.Resource).Schema

	assertValid := func(name string, fn func(any, string) ([]string, []error), val any) {
		t.Helper()
		if _, errs := fn(val, name); len(errs) != 0 {
			t.Errorf("expected %s=%v to be valid, got %v", name, val, errs)
		}
	}
	assertInvalid := func(name string, fn func(any, string) ([]string, []error), val any) {
		t.Helper()
		if _, errs := fn(val, name); len(errs) == 0 {
			t.Errorf("expected %s=%v to be invalid", name, val)
		}
	}

	for _, v := range []string{"always", "unless-stopped", "on-failure", "no"} {
		assertValid("restart_policy", r.Schema["restart_policy"].ValidateFunc, v)
	}
	assertInvalid("restart_policy", r.Schema["restart_policy"].ValidateFunc, "never")

	assertValid("max_retries", r.Schema["max_retries"].ValidateFunc, 0)
	assertValid("max_retries", r.Schema["max_retries"].ValidateFunc, 3)
	assertInvalid("max_retries", r.Schema["max_retries"].ValidateFunc, -1)

	for _, v := range []string{"running", "stopped"} {
		assertValid("desired_state", r.Schema["desired_state"].ValidateFunc, v)
	}
	assertInvalid("desired_state", r.Schema["desired_state"].ValidateFunc, "paused")

	for _, v := range []string{"filesystem", "lvm", "zfs"} {
		assertValid("volume.backend", volSchema["backend"].ValidateFunc, v)
	}
	assertInvalid("volume.backend", volSchema["backend"].ValidateFunc, "nfs")

	assertValid("volume.mount_path", volSchema["mount_path"].ValidateFunc, "/data")
	assertValid("volume.mount_path", volSchema["mount_path"].ValidateFunc, "/var/lib/app")
	assertInvalid("volume.mount_path", volSchema["mount_path"].ValidateFunc, "relative/path")
	assertInvalid("volume.mount_path", volSchema["mount_path"].ValidateFunc, "")

	assertValid("cpus", r.Schema["cpus"].ValidateFunc, 0.0)
	assertValid("cpus", r.Schema["cpus"].ValidateFunc, 2.5)
	assertInvalid("cpus", r.Schema["cpus"].ValidateFunc, -0.5)

	assertValid("memory_bytes", r.Schema["memory_bytes"].ValidateFunc, 0)
	assertValid("memory_bytes", r.Schema["memory_bytes"].ValidateFunc, 536870912)
	assertInvalid("memory_bytes", r.Schema["memory_bytes"].ValidateFunc, -1)
}

func TestContainerReadHydratesAllFields(t *testing.T) {
	r := resourceContainer()
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]any{})
	d.SetId("web-1")

	meta := &apiClient{
		controller: &fakeControllerClient{
			getWorkloadFn: func(_ context.Context, in *pb.GetWorkloadRequest, _ ...grpc.CallOption) (*pb.GetWorkloadResponse, error) {
				if in.GetWorkloadId() != "web-1" || in.GetKind() != pb.WorkloadKind_WORKLOAD_KIND_CONTAINER {
					t.Fatalf("unexpected GetWorkloadRequest: %+v", in)
				}
				return &pb.GetWorkloadResponse{
					Kind:         pb.WorkloadKind_WORKLOAD_KIND_CONTAINER,
					NodeId:       "node-01",
					TargetDc:     "dc-west",
					NodeLabels:   map[string]string{"gpu": "true"},
					AntiAffinity: "web-aa",
					ContainerSpec: &pb.ContainerSpec{
						Name:               "web-1",
						Image:              "nginx:1.27-alpine",
						Network:            "frontend",
						RestartPolicy:      "unless-stopped",
						MaxRetries:         2,
						Command:            []string{"nginx", "-g", "daemon off;"},
						Env:                map[string]string{"PORT": "80"},
						Ports:              []string{"8080:80"},
						Labels:             map[string]string{"app": "web"},
						DesiredState:       pb.WorkloadDesiredState_WORKLOAD_DESIRED_STATE_RUNNING,
						Cpus:               1.5,
						MemoryBytes:        536870912,
						RegistryCredential: "ghcr",
						Volumes: []*pb.ContainerVolumeMount{
							{Name: "html", MountPath: "/usr/share/nginx/html", SizeBytes: 104857600, Backend: "lvm"},
						},
					},
					ContainerInfo: &pb.ContainerInfo{
						Name:   "web-1",
						Image:  "nginx:1.27-alpine",
						NodeId: "node-01",
						Status: "running",
					},
				}, nil
			},
		},
	}

	diags := resourceContainerRead(context.Background(), d, meta)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if d.Id() != "web-1" {
		t.Fatalf("id = %q", d.Id())
	}
	checks := map[string]any{
		"name":                "web-1",
		"image":               "nginx:1.27-alpine",
		"network":             "frontend",
		"restart_policy":      "unless-stopped",
		"max_retries":         2,
		"desired_state":       "running",
		"cpus":                1.5,
		"memory_bytes":        536870912,
		"registry_credential": "ghcr",
		"target_dc":           "dc-west",
		"anti_affinity":       "web-aa",
		"node_id":             "node-01",
		"status":              "running",
	}
	for k, want := range checks {
		if got := d.Get(k); got != want {
			t.Errorf("%s = %v, want %v", k, got, want)
		}
	}
	if !reflect.DeepEqual(d.Get("node_labels"), map[string]any{"gpu": "true"}) {
		t.Errorf("node_labels = %#v", d.Get("node_labels"))
	}
	if !reflect.DeepEqual(d.Get("env"), map[string]any{"PORT": "80"}) {
		t.Errorf("env = %#v", d.Get("env"))
	}
	if !reflect.DeepEqual(d.Get("labels"), map[string]any{"app": "web"}) {
		t.Errorf("labels = %#v", d.Get("labels"))
	}
	if !reflect.DeepEqual(d.Get("ports"), []any{"8080:80"}) {
		t.Errorf("ports = %#v", d.Get("ports"))
	}
	if !reflect.DeepEqual(d.Get("command"), []any{"nginx", "-g", "daemon off;"}) {
		t.Errorf("command = %#v", d.Get("command"))
	}
	vols := d.Get("volume").([]any)
	if len(vols) != 1 {
		t.Fatalf("volume len = %d", len(vols))
	}
	vol0 := vols[0].(map[string]any)
	if vol0["name"] != "html" || vol0["mount_path"] != "/usr/share/nginx/html" || vol0["size_bytes"] != 104857600 || vol0["backend"] != "lvm" {
		t.Errorf("volume[0] = %#v", vol0)
	}
}

func TestContainerReadPreservesStateWhenRuntimeMissingAndClearsOnlyOnNotFound(t *testing.T) {
	r := resourceContainer()

	// Runtime ContainerInfo nil (e.g. node unreachable): must NOT clear state.
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]any{})
	d.SetId("web-1")
	meta := &apiClient{
		controller: &fakeControllerClient{
			getWorkloadFn: func(_ context.Context, _ *pb.GetWorkloadRequest, _ ...grpc.CallOption) (*pb.GetWorkloadResponse, error) {
				return &pb.GetWorkloadResponse{
					Kind:     pb.WorkloadKind_WORKLOAD_KIND_CONTAINER,
					NodeId:   "node-02",
					TargetDc: "dc-1",
					ContainerSpec: &pb.ContainerSpec{
						Name:  "web-1",
						Image: "nginx:1.27",
					},
					ContainerInfo: nil,
				}, nil
			},
		},
	}
	if diags := resourceContainerRead(context.Background(), d, meta); diags.HasError() {
		t.Fatalf("unexpected error: %v", diags)
	}
	if d.Id() != "web-1" {
		t.Fatalf("expected ID to be preserved when ContainerInfo is nil, got %q", d.Id())
	}
	if d.Get("image") != "nginx:1.27" || d.Get("target_dc") != "dc-1" {
		t.Fatalf("expected spec/placement hydrated, got image=%v target_dc=%v", d.Get("image"), d.Get("target_dc"))
	}

	// Controller NotFound: must clear state.
	metaNotFound := &apiClient{
		controller: &fakeControllerClient{
			getWorkloadFn: func(_ context.Context, _ *pb.GetWorkloadRequest, _ ...grpc.CallOption) (*pb.GetWorkloadResponse, error) {
				return nil, status.Error(codes.NotFound, "workload not found")
			},
		},
	}
	if diags := resourceContainerRead(context.Background(), d, metaNotFound); diags.HasError() {
		t.Fatalf("expected nil diags on NotFound, got %v", diags)
	}
	if d.Id() != "" {
		t.Fatalf("expected ID cleared on NotFound, got %q", d.Id())
	}

	// Controller Unavailable: must return error and keep ID.
	d.SetId("web-1")
	metaErr := &apiClient{
		controller: &fakeControllerClient{
			getWorkloadFn: func(_ context.Context, _ *pb.GetWorkloadRequest, _ ...grpc.CallOption) (*pb.GetWorkloadResponse, error) {
				return nil, status.Error(codes.Unavailable, "controller unreachable")
			},
		},
	}
	if diags := resourceContainerRead(context.Background(), d, metaErr); !diags.HasError() {
		t.Fatalf("expected error diagnostic on Unavailable")
	}
	if d.Id() != "web-1" {
		t.Fatalf("expected ID preserved on non-NotFound error, got %q", d.Id())
	}
}

func TestRegistryCredentialUpsertAndReadDoesNotStorePassword(t *testing.T) {
	r := resourceRegistryCredential()
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]any{
		"name":     "ghcr",
		"server":   "ghcr.io",
		"username": "bot",
		"password": "super-secret-token",
	})

	var gotReq *pb.CreateRegistryCredentialRequest
	meta := &apiClient{
		controller: &fakeControllerClient{
			createRegistryCredentialFn: func(_ context.Context, in *pb.CreateRegistryCredentialRequest, _ ...grpc.CallOption) (*pb.CreateRegistryCredentialResponse, error) {
				gotReq = in
				return &pb.CreateRegistryCredentialResponse{
					Credential: &pb.RegistryCredentialInfo{
						Name:      in.GetName(),
						Server:    in.GetServer(),
						Username:  in.GetUsername(),
						UpdatedAt: "2026-12-03T20:00:00Z",
					},
				}, nil
			},
			listRegistryCredentialsFn: func(_ context.Context, _ *pb.ListRegistryCredentialsRequest, _ ...grpc.CallOption) (*pb.ListRegistryCredentialsResponse, error) {
				return &pb.ListRegistryCredentialsResponse{
					Credentials: []*pb.RegistryCredentialInfo{
						{
							Name:      "ghcr",
							Server:    "ghcr.io",
							Username:  "bot",
							UpdatedAt: "2026-12-03T20:00:00Z",
						},
					},
				}, nil
			},
		},
	}

	if diags := resourceRegistryCredentialUpsert(context.Background(), d, meta); diags.HasError() {
		t.Fatalf("upsert failed: %v", diags)
	}
	if gotReq == nil || gotReq.GetPassword() != "super-secret-token" {
		t.Fatalf("expected password to be sent to controller, got %+v", gotReq)
	}

	// Simulate fresh read into empty state and ensure password is never written to state.
	dRead := schema.TestResourceDataRaw(t, r.Schema, map[string]any{})
	dRead.SetId("ghcr")
	if diags := resourceRegistryCredentialRead(context.Background(), dRead, meta); diags.HasError() {
		t.Fatalf("read failed: %v", diags)
	}
	if dRead.Get("server") != "ghcr.io" || dRead.Get("username") != "bot" || dRead.Get("updated_at") != "2026-12-03T20:00:00Z" {
		t.Fatalf("unexpected read state: server=%v username=%v updated_at=%v", dRead.Get("server"), dRead.Get("username"), dRead.Get("updated_at"))
	}
	if pw := dRead.Get("password").(string); pw != "" {
		t.Fatalf("expected password to remain empty in state after read, got %q", pw)
	}
}

func TestWorkloadDeprecatedAliasAndStateUpgrade(t *testing.T) {
	r := resourceWorkload()
	if err := r.InternalValidate(nil, true); err != nil {
		t.Fatalf("kcore_workload schema invalid: %v", err)
	}
	if !strings.Contains(r.DeprecationMessage, "kcore_container") {
		t.Fatalf("expected DeprecationMessage to point to kcore_container, got %q", r.DeprecationMessage)
	}
	if r.SchemaVersion != 1 || len(r.StateUpgraders) != 1 || r.StateUpgraders[0].Version != 0 {
		t.Fatalf("expected SchemaVersion=1 with v0 StateUpgrader")
	}

	upgraded, err := resourceWorkloadStateUpgradeV0(context.Background(), map[string]any{
		"name":    "legacy-app",
		"image":   "nginx:1.27",
		"state":   "CONTAINER_STATE_RUNNING",
		"node_id": "node-1",
	}, nil)
	if err != nil {
		t.Fatalf("state upgrade failed: %v", err)
	}
	if _, hasState := upgraded["state"]; hasState {
		t.Fatalf("expected legacy state key to be removed")
	}
	if upgraded["status"] != "CONTAINER_STATE_RUNNING" {
		t.Fatalf("expected status to inherit legacy state, got %v", upgraded["status"])
	}
}
