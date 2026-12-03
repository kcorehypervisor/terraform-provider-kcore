package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	pb "github.com/kcorehypervisor/terraform-provider-kcore/api/controller"
)

func resourceClusterUpdate() *schema.Resource {
	return &schema.Resource{
		Description:   "Host OS rollout (`kctl update cluster`). Destroy cancels the rollout. Reboot stays a kctl command.",
		CreateContext: resourceClusterUpdateCreate,
		ReadContext:   resourceClusterUpdateRead,
		DeleteContext: resourceClusterUpdateDelete,
		Schema: map[string]*schema.Schema{
			"name":             {Type: schema.TypeString, Required: true, ForceNew: true},
			"version":          {Type: schema.TypeString, Required: true, ForceNew: true},
			"flake_ref":        {Type: schema.TypeString, Required: true, ForceNew: true},
			"flake_rev":        {Type: schema.TypeString, Optional: true, ForceNew: true},
			"system_profile":   {Type: schema.TypeString, Optional: true, ForceNew: true},
			"node_ids":         {Type: schema.TypeList, Optional: true, ForceNew: true, Elem: &schema.Schema{Type: schema.TypeString}},
			"labels":           {Type: schema.TypeList, Optional: true, ForceNew: true, Elem: &schema.Schema{Type: schema.TypeString}},
			"all_nodes":        {Type: schema.TypeBool, Optional: true, ForceNew: true},
			"controllers_only": {Type: schema.TypeBool, Optional: true, ForceNew: true},
			"drain_vms":        {Type: schema.TypeBool, Optional: true, ForceNew: true},
			"strategy": {
				Type:         schema.TypeString,
				Optional:     true,
				ForceNew:     true,
				Default:      "one-at-a-time",
				Description:  "`one-at-a-time` or `canary`. A canary soaks on the new version while the controller compares it with the other nodes; the rest follow one at a time. Controllers before 0.7.0 refuse `canary`. `batch` and `per-dc` are refused.",
				ValidateFunc: validation.StringInSlice([]string{"one-at-a-time", "canary"}, false),
			},
			"canary_soak_seconds": {
				Type:         schema.TypeInt,
				Optional:     true,
				ForceNew:     true,
				Description:  "With `strategy = \"canary\"`: how long the canary soaks. 0 means one hour. At most 7 days.",
				ValidateFunc: validation.IntBetween(0, maxCanarySoakSeconds),
			},
			"canary_node": {
				Type:        schema.TypeString,
				Optional:    true,
				ForceNew:    true,
				Description: "With `strategy = \"canary\"`: the canary. Empty picks a node labelled `kcore.io/update-canary`, else the first node in rollout order. A node that runs a controller is refused unless every node does.",
			},
			"max_unavailable": {
				Type:        schema.TypeInt,
				Optional:    true,
				ForceNew:    true,
				Default:     1,
				Description: "Defaults to 1.",
			},
			"batch_size": {
				Type:     schema.TypeInt,
				Optional: true,
				ForceNew: true,
			},
			"activation": {
				Type:         schema.TypeString,
				Optional:     true,
				ForceNew:     true,
				Description:  "test, switch, boot, or auto. Reboot stays `kctl update cluster reboot`.",
				ValidateFunc: validation.StringInSlice([]string{"", "test", "switch", "boot", "auto"}, false),
			},
			"nixpkgs_rev": {Type: schema.TypeString, Optional: true, ForceNew: true},
			"update_kind": {
				Type:         schema.TypeString,
				Optional:     true,
				ForceNew:     true,
				Default:      "kcore",
				Description:  "`kcore` or `nixpkgs`. Defaults to `kcore`.",
				ValidateFunc: validation.StringInSlice([]string{"kcore", "nixpkgs"}, false),
			},
			"requires_nixpkgs": {Type: schema.TypeBool, Optional: true, ForceNew: true},
			"schema_version": {
				Type:     schema.TypeInt,
				Optional: true,
				ForceNew: true,
			},
			"previous_schema_version": {
				Type:     schema.TypeInt,
				Optional: true,
				ForceNew: true,
			},
			"min_compatible_reader": {
				Type:     schema.TypeInt,
				Optional: true,
				ForceNew: true,
			},
			"tested_os_pins": {
				Type:        schema.TypeList,
				Optional:    true,
				ForceNew:    true,
				Description: "Pins from the kcore release manifest.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"nixpkgs_rev":        {Type: schema.TypeString, Optional: true},
						"ceph_rev":           {Type: schema.TypeString, Optional: true},
						"ceph_sha256":        {Type: schema.TypeString, Optional: true},
						"kubernetes_version": {Type: schema.TypeString, Optional: true},
					},
				},
			},
			"approval": {
				Type:         schema.TypeString,
				Optional:     true,
				ForceNew:     true,
				Default:      "manual",
				ValidateFunc: validation.StringInSlice([]string{"manual", "auto-non-disruptive", "auto"}, false),
			},
			"approve": {
				Type:        schema.TypeBool,
				Optional:    true,
				ForceNew:    true,
				Description: "Call approve after create when approval is manual.",
			},
			"phase":           {Type: schema.TypeString, Computed: true},
			"approval_status": {Type: schema.TypeString, Computed: true},
		},
	}
}

// maxCanarySoakSeconds matches the controller's limit.
const maxCanarySoakSeconds = 7 * 86400

func updateStrategy(name string) pb.ClusterUpdateStrategyType {
	switch name {
	case "canary":
		return pb.ClusterUpdateStrategyType_CLUSTER_UPDATE_STRATEGY_CANARY
	case "batch":
		return pb.ClusterUpdateStrategyType_CLUSTER_UPDATE_STRATEGY_BATCH
	case "per-dc":
		return pb.ClusterUpdateStrategyType_CLUSTER_UPDATE_STRATEGY_PER_DC
	default:
		return pb.ClusterUpdateStrategyType_CLUSTER_UPDATE_STRATEGY_ONE_AT_A_TIME
	}
}

func updateActivation(name string) pb.ClusterUpdateActivationMode {
	switch name {
	case "test":
		return pb.ClusterUpdateActivationMode_CLUSTER_UPDATE_ACTIVATION_TEST
	case "switch":
		return pb.ClusterUpdateActivationMode_CLUSTER_UPDATE_ACTIVATION_SWITCH
	case "boot":
		return pb.ClusterUpdateActivationMode_CLUSTER_UPDATE_ACTIVATION_BOOT
	case "auto":
		return pb.ClusterUpdateActivationMode_CLUSTER_UPDATE_ACTIVATION_AUTO
	default:
		return pb.ClusterUpdateActivationMode_CLUSTER_UPDATE_ACTIVATION_UNSPECIFIED
	}
}

func updateApproval(name string) pb.ClusterUpdateApprovalPolicy {
	switch name {
	case "auto-non-disruptive":
		return pb.ClusterUpdateApprovalPolicy_CLUSTER_UPDATE_APPROVAL_AUTO_NON_DISRUPTIVE
	case "auto":
		return pb.ClusterUpdateApprovalPolicy_CLUSTER_UPDATE_APPROVAL_AUTO
	default:
		return pb.ClusterUpdateApprovalPolicy_CLUSTER_UPDATE_APPROVAL_MANUAL
	}
}

func rowString(row map[string]interface{}, key string) string {
	v, ok := row[key].(string)
	if !ok {
		return ""
	}
	return v
}

func testedOsPins(d *schema.ResourceData) []*pb.TestedOsPin {
	raw, ok := d.GetOk("tested_os_pins")
	if !ok {
		return nil
	}
	var pins []*pb.TestedOsPin
	for _, item := range raw.([]interface{}) {
		row, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		pins = append(pins, &pb.TestedOsPin{
			NixpkgsRev:        rowString(row, "nixpkgs_rev"),
			CephRev:           rowString(row, "ceph_rev"),
			CephSha256:        rowString(row, "ceph_sha256"),
			KubernetesVersion: rowString(row, "kubernetes_version"),
		})
	}
	return pins
}

func clusterUpdateSpec(d *schema.ResourceData) *pb.ClusterUpdateSpec {
	return &pb.ClusterUpdateSpec{
		Name: s(d, "name"),
		Target: &pb.ClusterUpdateTarget{
			Version:       s(d, "version"),
			FlakeRef:      s(d, "flake_ref"),
			FlakeRev:      s(d, "flake_rev"),
			NixpkgsRev:    s(d, "nixpkgs_rev"),
			SystemProfile: s(d, "system_profile"),
		},
		Selector: &pb.ClusterUpdateSelector{
			NodeIds:         strList(d, "node_ids"),
			Labels:          strList(d, "labels"),
			AllNodes:        b(d, "all_nodes"),
			ControllersOnly: b(d, "controllers_only"),
		},
		Strategy: &pb.ClusterUpdateStrategy{
			Type:              updateStrategy(s(d, "strategy")),
			MaxUnavailable:    toInt32(d.Get("max_unavailable").(int)),
			BatchSize:         toInt32(d.Get("batch_size").(int)),
			CanarySoakSeconds: toInt32(d.Get("canary_soak_seconds").(int)),
			CanaryNodeId:      s(d, "canary_node"),
		},
		DrainVms:              b(d, "drain_vms"),
		ActivationMode:        updateActivation(s(d, "activation")),
		ApprovalPolicy:        updateApproval(s(d, "approval")),
		UpdateKind:            s(d, "update_kind"),
		RequiresNixpkgs:       b(d, "requires_nixpkgs"),
		TestedOsPins:          testedOsPins(d),
		SchemaVersion:         toInt32(d.Get("schema_version").(int)),
		PreviousSchemaVersion: toInt32(d.Get("previous_schema_version").(int)),
		MinCompatibleReader:   toInt32(d.Get("min_compatible_reader").(int)),
	}
}

func resourceClusterUpdateCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	c := api(meta).controller
	resp, err := c.CreateClusterUpdate(ctx, &pb.CreateClusterUpdateRequest{Spec: clusterUpdateSpec(d)})
	if err != nil {
		return diag.FromErr(err)
	}
	if err := fail(resp.Success, ""); err != nil {
		return diag.FromErr(err)
	}
	if b(d, "approve") {
		ap, err := c.ApproveClusterUpdate(ctx, &pb.ApproveClusterUpdateRequest{Name: s(d, "name")})
		if err != nil {
			return diag.FromErr(err)
		}
		if err := fail(ap.Success, ""); err != nil {
			return diag.FromErr(err)
		}
	}
	d.SetId(s(d, "name"))
	return resourceClusterUpdateRead(ctx, d, meta)
}

func resourceClusterUpdateRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	resp, err := api(meta).controller.GetClusterUpdate(ctx, &pb.GetClusterUpdateRequest{Name: d.Id()})
	if err != nil || resp.GetClusterUpdate() == nil || resp.ClusterUpdate.GetSpec() == nil {
		d.SetId("")
		return nil
	}
	d.Set("phase", resp.ClusterUpdate.Phase.String())
	d.Set("approval_status", resp.ClusterUpdate.ApprovalStatus.String())
	return nil
}

func resourceClusterUpdateDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	resp, err := api(meta).controller.CancelClusterUpdate(ctx, &pb.CancelClusterUpdateRequest{Name: d.Id()})
	if err != nil {
		return diag.FromErr(err)
	}
	if err := fail(resp.Success, ""); err != nil {
		return diag.FromErr(err)
	}
	d.SetId("")
	return nil
}

func resourceWorkloadV0() *schema.Resource {
	return &schema.Resource{
		Schema: map[string]*schema.Schema{
			"name":          {Type: schema.TypeString, Required: true, ForceNew: true},
			"image":         {Type: schema.TypeString, Required: true, ForceNew: true},
			"network":       {Type: schema.TypeString, Optional: true, ForceNew: true},
			"command":       {Type: schema.TypeList, Optional: true, ForceNew: true, Elem: &schema.Schema{Type: schema.TypeString}},
			"env":           {Type: schema.TypeMap, Optional: true, ForceNew: true, Elem: &schema.Schema{Type: schema.TypeString}},
			"ports":         {Type: schema.TypeList, Optional: true, ForceNew: true, Elem: &schema.Schema{Type: schema.TypeString}},
			"target_node":   {Type: schema.TypeString, Optional: true, ForceNew: true},
			"desired_state": {Type: schema.TypeString, Optional: true, Default: "running", ValidateFunc: validation.StringInSlice([]string{"running", "stopped"}, false)},
			"state":         {Type: schema.TypeString, Computed: true},
			"node_id":       {Type: schema.TypeString, Computed: true},
		},
	}
}

func resourceWorkloadStateUpgradeV0(_ context.Context, rawState map[string]any, _ any) (map[string]any, error) {
	if rawState == nil {
		return nil, nil
	}
	if state, ok := rawState["state"]; ok {
		if _, hasStatus := rawState["status"]; !hasStatus {
			rawState["status"] = state
		}
		delete(rawState, "state")
	}
	return rawState, nil
}

func resourceWorkload() *schema.Resource {
	return &schema.Resource{
		Description:        "Deprecated alias for `kcore_container` (`kctl workload`). Migrate existing resources to `kcore_container` using a `moved` block or `terraform state mv`. VMs should use `kcore_vm`.",
		DeprecationMessage: "kcore_workload is deprecated; use kcore_container instead (and kcore_vm for VMs).",
		SchemaVersion:      1,
		StateUpgraders: []schema.StateUpgrader{
			{
				Type:    resourceWorkloadV0().CoreConfigSchema().ImpliedType(),
				Upgrade: resourceWorkloadStateUpgradeV0,
				Version: 0,
			},
		},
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
