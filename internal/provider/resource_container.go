package provider

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/kcorehypervisor/terraform-provider-kcore/api/controller"
)

func isNotFoundErr(err error) bool {
	return status.Code(err) == codes.NotFound
}

func validateAbsolutePath(val any, key string) ([]string, []error) {
	v, ok := val.(string)
	if !ok || !strings.HasPrefix(v, "/") {
		return nil, []error{fmt.Errorf("%q must be an absolute path starting with /", key)}
	}
	return nil, nil
}

func getWriteOnlyString(d *schema.ResourceData, attr string) string {
	val, diags := d.GetRawConfigAt(cty.GetAttrPath(attr))
	if !diags.HasError() && !val.IsNull() && val.IsKnown() && val.Type() == cty.String {
		return val.AsString()
	}
	if v, ok := d.Get(attr).(string); ok {
		return v
	}
	return ""
}

func containerResourceSchema() map[string]*schema.Schema {
	return map[string]*schema.Schema{
		"name": {
			Type:        schema.TypeString,
			Required:    true,
			ForceNew:    true,
			Description: "Unique container name.",
		},
		"image": {
			Type:        schema.TypeString,
			Required:    true,
			Description: "OCI image reference (e.g. nginx:1.27-alpine). Updating re-creates the container while keeping volumes.",
		},
		"registry_credential": {
			Type:        schema.TypeString,
			Optional:    true,
			Description: "Name of a kcore_registry_credential for private registries.",
		},
		"restart_policy": {
			Type:         schema.TypeString,
			Optional:     true,
			Default:      "always",
			ValidateFunc: validation.StringInSlice([]string{"always", "unless-stopped", "on-failure", "no"}, false),
			Description:  "Restart policy: always, unless-stopped, on-failure, or no.",
		},
		"max_retries": {
			Type:         schema.TypeInt,
			Optional:     true,
			Default:      0,
			ValidateFunc: validateMaxRetries,
			Description:  "Maximum restart retries when restart_policy is on-failure.",
		},
		"target_node": {
			Type:        schema.TypeString,
			Optional:    true,
			ForceNew:    true,
			Description: "Pin container to a specific node ID or address.",
		},
		"target_dc": {
			Type:        schema.TypeString,
			Optional:    true,
			ForceNew:    true,
			Description: "Schedule container in a specific datacenter.",
		},
		"node_labels": {
			Type:        schema.TypeMap,
			Optional:    true,
			ForceNew:    true,
			Elem:        &schema.Schema{Type: schema.TypeString},
			Description: "Required node labels for placement.",
		},
		"anti_affinity": {
			Type:        schema.TypeString,
			Optional:    true,
			ForceNew:    true,
			Description: "Anti-affinity group name shared with VMs and other containers.",
		},
		"network": {
			Type:        schema.TypeString,
			Optional:    true,
			ForceNew:    true,
			Description: "kcore network name to attach the container to.",
		},
		"ports": {
			Type:        schema.TypeList,
			Optional:    true,
			Elem:        &schema.Schema{Type: schema.TypeString},
			Description: "Published ports (e.g. 8080:80).",
		},
		"env": {
			Type:        schema.TypeMap,
			Optional:    true,
			Sensitive:   true,
			Elem:        &schema.Schema{Type: schema.TypeString},
			Description: "Environment variables passed to the container. Note: values are stored in Terraform state (Sensitive only redacts CLI output).",
		},
		"command": {
			Type:        schema.TypeList,
			Optional:    true,
			Elem:        &schema.Schema{Type: schema.TypeString},
			Description: "Command and arguments overriding the image CMD.",
		},
		"labels": {
			Type:        schema.TypeMap,
			Optional:    true,
			Elem:        &schema.Schema{Type: schema.TypeString},
			Description: "Additional container labels.",
		},
		"cpus": {
			Type:         schema.TypeFloat,
			Optional:     true,
			Default:      0,
			ValidateFunc: validation.FloatAtLeast(0),
			Description:  "CPU limit (fractional cores, e.g. 2.0).",
		},
		"memory_bytes": {
			Type:         schema.TypeInt,
			Optional:     true,
			Default:      0,
			ValidateFunc: validation.IntAtLeast(0),
			Description:  "Memory limit in bytes.",
		},
		"volume": {
			Type:        schema.TypeList,
			Optional:    true,
			Description: "Persistent volumes mounted into the container.",
			Elem: &schema.Resource{
				Schema: map[string]*schema.Schema{
					"name": {
						Type:     schema.TypeString,
						Required: true,
					},
					"mount_path": {
						Type:         schema.TypeString,
						Required:     true,
						ValidateFunc: validateAbsolutePath,
					},
					"size_bytes": {
						Type:         schema.TypeInt,
						Optional:     true,
						Default:      0,
						ValidateFunc: validation.IntAtLeast(0),
					},
					"backend": {
						Type:         schema.TypeString,
						Optional:     true,
						Default:      "filesystem",
						ValidateFunc: validation.StringInSlice([]string{"filesystem", "lvm", "zfs"}, false),
					},
				},
			},
		},
		"desired_state": {
			Type:         schema.TypeString,
			Optional:     true,
			Default:      "running",
			ValidateFunc: validation.StringInSlice([]string{"running", "stopped"}, false),
			Description:  "Desired state: running or stopped.",
		},
		"delete_volumes": {
			Type:        schema.TypeBool,
			Optional:    true,
			Default:     false,
			Description: "Whether to delete attached volumes when destroying the container.",
		},
		"node_id": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "Node hosting the container.",
		},
		"status": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "Last reported runtime status.",
		},
	}
}

func resourceContainer() *schema.Resource {
	return &schema.Resource{
		Description:   "Manages an OCI container workload on a kcore cluster via kcore-containerd.",
		CreateContext: resourceContainerUpsert,
		ReadContext:   resourceContainerRead,
		UpdateContext: resourceContainerUpsert,
		DeleteContext: resourceContainerDelete,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},
		Schema: containerResourceSchema(),
	}
}

func buildContainerCreateRequest(d *schema.ResourceData) *pb.CreateWorkloadRequest {
	env := map[string]string{}
	for k, v := range d.Get("env").(map[string]any) {
		env[k] = v.(string)
	}
	labels := map[string]string{}
	for k, v := range d.Get("labels").(map[string]any) {
		labels[k] = v.(string)
	}
	nodeLabels := map[string]string{}
	for k, v := range d.Get("node_labels").(map[string]any) {
		nodeLabels[k] = v.(string)
	}
	var ports []string
	for _, p := range d.Get("ports").([]any) {
		ports = append(ports, p.(string))
	}
	var cmd []string
	for _, c := range d.Get("command").([]any) {
		cmd = append(cmd, c.(string))
	}
	var vols []*pb.ContainerVolumeMount
	for _, raw := range d.Get("volume").([]any) {
		m := raw.(map[string]any)
		vols = append(vols, &pb.ContainerVolumeMount{
			Name:      m["name"].(string),
			MountPath: m["mount_path"].(string),
			SizeBytes: int64(m["size_bytes"].(int)),
			Backend:   m["backend"].(string),
		})
	}
	desired := pb.WorkloadDesiredState_WORKLOAD_DESIRED_STATE_RUNNING
	if d.Get("desired_state").(string) == "stopped" {
		desired = pb.WorkloadDesiredState_WORKLOAD_DESIRED_STATE_STOPPED
	}
	return &pb.CreateWorkloadRequest{
		Kind:         pb.WorkloadKind_WORKLOAD_KIND_CONTAINER,
		TargetNode:   d.Get("target_node").(string),
		TargetDc:     d.Get("target_dc").(string),
		NodeLabels:   nodeLabels,
		AntiAffinity: d.Get("anti_affinity").(string),
		ContainerSpec: &pb.ContainerSpec{
			Name:               d.Get("name").(string),
			Image:              d.Get("image").(string),
			Network:            d.Get("network").(string),
			Command:            cmd,
			Env:                env,
			Ports:              ports,
			DesiredState:       desired,
			RestartPolicy:      d.Get("restart_policy").(string),
			MaxRetries:         toUint32(d.Get("max_retries").(int)),
			Volumes:            vols,
			Cpus:               d.Get("cpus").(float64),
			MemoryBytes:        int64(d.Get("memory_bytes").(int)),
			Labels:             labels,
			RegistryCredential: d.Get("registry_credential").(string),
		},
	}
}

func resourceContainerUpsert(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*apiClient)
	req := buildContainerCreateRequest(d)
	resp, err := c.controller.CreateWorkload(ctx, req)
	if err != nil {
		return diag.FromErr(err)
	}
	d.SetId(d.Get("name").(string))
	_ = d.Set("node_id", resp.GetNodeId())
	return resourceContainerRead(ctx, d, meta)
}

func flattenContainerDesiredState(state pb.WorkloadDesiredState) string {
	if state == pb.WorkloadDesiredState_WORKLOAD_DESIRED_STATE_STOPPED {
		return "stopped"
	}
	return "running"
}

func flattenContainerVolumes(vols []*pb.ContainerVolumeMount) []map[string]any {
	out := make([]map[string]any, 0, len(vols))
	for _, v := range vols {
		out = append(out, map[string]any{
			"name":       v.GetName(),
			"mount_path": v.GetMountPath(),
			"size_bytes": int(v.GetSizeBytes()),
			"backend":    v.GetBackend(),
		})
	}
	return out
}

func resourceContainerRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*apiClient)
	resp, err := c.controller.GetWorkload(ctx, &pb.GetWorkloadRequest{
		Kind:       pb.WorkloadKind_WORKLOAD_KIND_CONTAINER,
		WorkloadId: d.Id(),
	})
	if err != nil {
		if isNotFoundErr(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	_ = d.Set("node_id", resp.GetNodeId())
	_ = d.Set("target_dc", resp.GetTargetDc())
	_ = d.Set("node_labels", resp.GetNodeLabels())
	_ = d.Set("anti_affinity", resp.GetAntiAffinity())

	if spec := resp.GetContainerSpec(); spec != nil {
		_ = d.Set("name", spec.GetName())
		_ = d.Set("image", spec.GetImage())
		_ = d.Set("network", spec.GetNetwork())
		if spec.GetRestartPolicy() != "" {
			_ = d.Set("restart_policy", spec.GetRestartPolicy())
		}
		_ = d.Set("max_retries", int(spec.GetMaxRetries()))
		_ = d.Set("command", spec.GetCommand())
		_ = d.Set("env", spec.GetEnv())
		_ = d.Set("ports", spec.GetPorts())
		_ = d.Set("labels", spec.GetLabels())
		_ = d.Set("volume", flattenContainerVolumes(spec.GetVolumes()))
		_ = d.Set("desired_state", flattenContainerDesiredState(spec.GetDesiredState()))
		_ = d.Set("cpus", spec.GetCpus())
		_ = d.Set("memory_bytes", int(spec.GetMemoryBytes()))
		_ = d.Set("registry_credential", spec.GetRegistryCredential())
	}

	if info := resp.GetContainerInfo(); info != nil {
		if resp.GetContainerSpec() == nil {
			_ = d.Set("name", info.GetName())
			_ = d.Set("image", info.GetImage())
		}
		if info.GetNodeId() != "" {
			_ = d.Set("node_id", info.GetNodeId())
		}
		_ = d.Set("status", info.GetStatus())
	}

	return nil
}

func resourceContainerDelete(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*apiClient)
	_, err := c.controller.DeleteWorkload(ctx, &pb.DeleteWorkloadRequest{
		Kind:          pb.WorkloadKind_WORKLOAD_KIND_CONTAINER,
		WorkloadId:    d.Id(),
		DeleteVolumes: d.Get("delete_volumes").(bool),
	})
	if err != nil && !isNotFoundErr(err) {
		return diag.FromErr(err)
	}
	return nil
}

func resourceRegistryCredential() *schema.Resource {
	return &schema.Resource{
		Description:   "Manages an encrypted OCI registry credential on the kcore controller.",
		CreateContext: resourceRegistryCredentialUpsert,
		ReadContext:   resourceRegistryCredentialRead,
		UpdateContext: resourceRegistryCredentialUpsert,
		DeleteContext: resourceRegistryCredentialDelete,
		Schema: map[string]*schema.Schema{
			"name": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "Unique credential name referenced by kcore_container.registry_credential.",
			},
			"server": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "Registry hostname (e.g. registry.example.com).",
			},
			"username": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "Registry username.",
			},
			"password": {
				Type:        schema.TypeString,
				Required:    true,
				Sensitive:   true,
				WriteOnly:   true,
				Description: "Registry password or token (write-only; requires Terraform 1.11+ and is never persisted to state or plan).",
			},
			"updated_at": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Last update timestamp.",
			},
		},
	}
}

func resourceRegistryCredentialUpsert(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*apiClient)
	resp, err := c.controller.CreateRegistryCredential(ctx, &pb.CreateRegistryCredentialRequest{
		Name:     d.Get("name").(string),
		Server:   d.Get("server").(string),
		Username: d.Get("username").(string),
		Password: getWriteOnlyString(d, "password"),
	})
	if err != nil {
		return diag.FromErr(err)
	}
	d.SetId(d.Get("name").(string))
	if cred := resp.GetCredential(); cred != nil {
		_ = d.Set("updated_at", cred.GetUpdatedAt())
	}
	return nil
}

func resourceRegistryCredentialRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*apiClient)
	resp, err := c.controller.ListRegistryCredentials(ctx, &pb.ListRegistryCredentialsRequest{})
	if err != nil {
		return diag.FromErr(err)
	}
	for _, cred := range resp.GetCredentials() {
		if cred.GetName() == d.Id() {
			_ = d.Set("name", cred.GetName())
			_ = d.Set("server", cred.GetServer())
			_ = d.Set("username", cred.GetUsername())
			_ = d.Set("updated_at", cred.GetUpdatedAt())
			return nil
		}
	}
	d.SetId("")
	return nil
}

func resourceRegistryCredentialDelete(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*apiClient)
	_, err := c.controller.DeleteRegistryCredential(ctx, &pb.DeleteRegistryCredentialRequest{
		Name: d.Id(),
	})
	if err != nil && !isNotFoundErr(err) {
		return diag.FromErr(err)
	}
	return nil
}

// validateMaxRetries accepts integers in [0, math.MaxUint32]. The bound is
// checked in int64 so the check compiles on 32-bit targets too.
func validateMaxRetries(v interface{}, k string) ([]string, []error) {
	n, ok := v.(int)
	if !ok {
		return nil, []error{fmt.Errorf("%s must be an integer", k)}
	}
	if int64(n) < 0 || int64(n) > math.MaxUint32 {
		return nil, []error{fmt.Errorf("%s must be between 0 and %d, got %d", k, uint64(math.MaxUint32), n)}
	}
	return nil, nil
}

// toUint32 converts a schema int that validation has already bounded to
// [0, math.MaxUint32]. Out-of-range values are clamped rather than wrapped.
func toUint32(v int) uint32 {
	if v < 0 {
		return 0
	}
	if int64(v) > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}
