package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	pb "github.com/kcorehypervisor/terraform-provider-kcore/api/controller"
)

func resourceNixConfig() *schema.Resource {
	return &schema.Resource{
		Description:   "Operator Nix fragment (`kind: NixConfig`) applied to selected kcoreOS nodes. The fragment is stored under `/etc/nixos/operator.d`; apply waits until every selected node confirms the new generation.",
		CreateContext: resourceNixConfigUpsert,
		ReadContext:   resourceNixConfigRead,
		UpdateContext: resourceNixConfigUpsert,
		DeleteContext: resourceNixConfigDelete,
		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(30 * time.Minute),
			Update: schema.DefaultTimeout(30 * time.Minute),
		},
		Schema: map[string]*schema.Schema{
			"name": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "NixConfig name (`metadata.name`).",
			},
			"nix": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "Complete contents of the Nix module fragment. Use `file()` to keep the fragment in a `.nix` file.",
			},
			"selector": {
				Type:        schema.TypeList,
				Required:    true,
				MinItems:    1,
				MaxItems:    1,
				Description: "Nodes that receive the fragment. At least one selector field must be set.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"node_ids": {
						Type:        schema.TypeSet,
						Optional:    true,
						Elem:        &schema.Schema{Type: schema.TypeString},
						Description: "Exact node IDs.",
					},
					"labels": {
						Type:        schema.TypeSet,
						Optional:    true,
						Elem:        &schema.Schema{Type: schema.TypeString},
						Description: "Labels every selected node must have.",
					},
					"datacenters": {
						Type:        schema.TypeSet,
						Optional:    true,
						Elem:        &schema.Schema{Type: schema.TypeString},
						Description: "Datacenter IDs.",
					},
					"all_nodes": {
						Type:        schema.TypeBool,
						Optional:    true,
						Description: "Select every node.",
					},
					"controllers_only": {
						Type:        schema.TypeBool,
						Optional:    true,
						Description: "Select controller nodes only.",
					},
				}},
			},
			"params": {
				Type:             schema.TypeString,
				Optional:         true,
				Default:          "{}",
				ValidateFunc:     validation.StringIsJSON,
				DiffSuppressFunc: suppressEquivalentJSON,
				StateFunc:        normalizeJSON,
				Description:      "JSON object passed to the Nix module as `params`. Use `jsonencode()` for literals and `fromNode` or `fromConfig` references.",
			},
			"depends_on_configs": {
				Type:        schema.TypeSet,
				Optional:    true,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: "Names of NixConfig resources that must be applied first. This maps to `spec.dependsOn`; the attribute avoids Terraform's reserved `depends_on` name.",
			},
			"ready": {
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Description: "Post-switch readiness checks.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"units": {
						Type:        schema.TypeSet,
						Optional:    true,
						Elem:        &schema.Schema{Type: schema.TypeString},
						Description: "Systemd units that must be active.",
					},
					"tcp": {
						Type:        schema.TypeSet,
						Optional:    true,
						Elem:        &schema.Schema{Type: schema.TypeInt, ValidateFunc: validation.IntBetween(1, 65535)},
						Description: "Local TCP ports that must accept connections.",
					},
					"timeout_seconds": {
						Type:         schema.TypeInt,
						Optional:     true,
						ValidateFunc: validation.IntAtLeast(0),
						Description:  "Readiness timeout. Zero uses the controller default.",
					},
				}},
			},
			"rollout": {
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Description: "Rollout concurrency.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"max_parallel": {
						Type:         schema.TypeInt,
						Optional:     true,
						Default:      1,
						ValidateFunc: validation.IntAtLeast(1),
						Description:  "Maximum nodes applying this fragment at once.",
					},
				}},
			},
			"secret_files": {
				Type:        schema.TypeMap,
				Optional:    true,
				Sensitive:   true,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: "Write-only map of secret basename to file content. Values are sent only on create or when this map changes, and remain stored in Terraform state.",
			},
			"generation": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "Stored NixConfig generation.",
			},
			"operator": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Operator that last applied the fragment.",
			},
			"nix_sha256": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "SHA-256 of the stored Nix fragment.",
			},
			"secret_file_names": {
				Type:        schema.TypeList,
				Computed:    true,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: "Secret basenames returned by the controller. Secret contents are never read.",
			},
			"node_status": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Per-node rollout status.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"node_id":             {Type: schema.TypeString, Computed: true},
					"observed_generation": {Type: schema.TypeInt, Computed: true},
					"phase":               {Type: schema.TypeString, Computed: true},
					"message":             {Type: schema.TypeString, Computed: true},
					"sha256":              {Type: schema.TypeString, Computed: true},
					"toplevel":            {Type: schema.TypeString, Computed: true},
					"outputs_json":        {Type: schema.TypeString, Computed: true},
				}},
			},
		},
	}
}

func resourceNixConfigUpsert(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client := api(meta).controller
	name := strings.TrimSpace(s(d, "name"))
	specJSON, err := nixConfigSpecJSON(d)
	if err != nil {
		return diag.FromErr(err)
	}

	plan, err := client.PlanNixConfigSpec(ctx, &pb.PlanNixConfigSpecRequest{Name: name, SpecJson: specJSON})
	if err != nil {
		return diag.FromErr(fmt.Errorf("planning NixConfig %s: %w", name, err))
	}
	if !plan.GetOk() || len(plan.GetRefusedFields()) > 0 {
		detail := plan.GetMessage()
		if len(plan.GetRefusedFields()) > 0 {
			detail = fmt.Sprintf("%s (refused: %s)", detail, strings.Join(plan.GetRefusedFields(), ", "))
		}
		return diag.Errorf("NixConfig %s plan was refused: %s", name, strings.TrimSpace(detail))
	}

	req := &pb.ApplyNixConfigSpecRequest{Name: name, SpecJson: specJSON}
	if d.IsNewResource() || d.HasChange("secret_files") {
		req.Secrets = nixConfigSecrets(d)
	}
	applied, err := client.ApplyNixConfigSpec(ctx, req)
	if err != nil {
		return diag.FromErr(fmt.Errorf("applying NixConfig %s: %w", name, err))
	}
	d.SetId(name)

	timeout := d.Timeout(schema.TimeoutUpdate)
	if d.IsNewResource() {
		timeout = d.Timeout(schema.TimeoutCreate)
	}
	if err := waitForNixConfig(ctx, client, name, applied.GetGeneration(), timeout); err != nil {
		return diag.FromErr(err)
	}
	return resourceNixConfigRead(ctx, d, meta)
}

func resourceNixConfigRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	record, err := api(meta).controller.GetNixConfigSpec(ctx, &pb.GetNixConfigSpecRequest{Name: d.Id()})
	if err != nil {
		if grpcNotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(fmt.Errorf("reading NixConfig %s: %w", d.Id(), err))
	}
	if record.GetName() == "" {
		d.SetId("")
		return nil
	}

	if err := d.Set("name", record.GetName()); err != nil {
		return diag.FromErr(err)
	}
	if err := refreshNixConfigSpec(d, record.GetSpecJson()); err != nil {
		return diag.FromErr(fmt.Errorf("reading NixConfig %s spec: %w", d.Id(), err))
	}
	if err := d.Set("generation", uint64ToTerraformInt(record.GetGeneration())); err != nil {
		return diag.FromErr(err)
	}
	if err := d.Set("operator", record.GetOperator()); err != nil {
		return diag.FromErr(err)
	}
	if err := d.Set("nix_sha256", record.GetNixSha256()); err != nil {
		return diag.FromErr(err)
	}
	if err := d.Set("secret_file_names", record.GetSecretNames()); err != nil {
		return diag.FromErr(err)
	}

	nodes := make([]map[string]interface{}, 0, len(record.GetNodes()))
	for _, node := range record.GetNodes() {
		nodes = append(nodes, map[string]interface{}{
			"node_id":             node.GetNodeId(),
			"observed_generation": uint64ToTerraformInt(node.GetObservedGeneration()),
			"phase":               node.GetPhase(),
			"message":             node.GetMessage(),
			"sha256":              node.GetSha256(),
			"toplevel":            node.GetToplevel(),
			"outputs_json":        node.GetOutputsJson(),
		})
	}
	if err := d.Set("node_status", nodes); err != nil {
		return diag.FromErr(err)
	}
	// secret_files is write-only. Keep its configured contents in state.
	return nil
}

func refreshNixConfigSpec(d *schema.ResourceData, specJSON string) error {
	var spec struct {
		Selector struct {
			NodeIDs         []string `json:"nodeIds"`
			Labels          []string `json:"labels"`
			Datacenters     []string `json:"datacenters"`
			AllNodes        bool     `json:"allNodes"`
			ControllersOnly bool     `json:"controllersOnly"`
		} `json:"selector"`
		Nix       string          `json:"nix"`
		Params    json.RawMessage `json:"params"`
		DependsOn []string        `json:"dependsOn"`
		Ready     struct {
			Units          []string `json:"units"`
			TCP            []int    `json:"tcp"`
			TimeoutSeconds int      `json:"timeoutSeconds"`
		} `json:"ready"`
		Rollout struct {
			MaxParallel int `json:"maxParallel"`
		} `json:"rollout"`
	}
	if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
		return fmt.Errorf("invalid spec JSON returned by controller: %w", err)
	}
	if err := d.Set("nix", spec.Nix); err != nil {
		return err
	}
	if err := d.Set("selector", []interface{}{map[string]interface{}{
		"node_ids":         spec.Selector.NodeIDs,
		"labels":           spec.Selector.Labels,
		"datacenters":      spec.Selector.Datacenters,
		"all_nodes":        spec.Selector.AllNodes,
		"controllers_only": spec.Selector.ControllersOnly,
	}}); err != nil {
		return err
	}
	params := spec.Params
	if len(params) == 0 || string(params) == "null" {
		params = json.RawMessage(`{}`)
	}
	if err := d.Set("params", string(params)); err != nil {
		return err
	}
	if err := d.Set("depends_on_configs", spec.DependsOn); err != nil {
		return err
	}

	readyConfigured := len(d.Get("ready").([]interface{})) > 0
	if readyConfigured || len(spec.Ready.Units) > 0 || len(spec.Ready.TCP) > 0 || spec.Ready.TimeoutSeconds != 0 {
		if err := d.Set("ready", []interface{}{map[string]interface{}{
			"units":           spec.Ready.Units,
			"tcp":             spec.Ready.TCP,
			"timeout_seconds": spec.Ready.TimeoutSeconds,
		}}); err != nil {
			return err
		}
	} else if err := d.Set("ready", nil); err != nil {
		return err
	}

	maxParallel := spec.Rollout.MaxParallel
	if maxParallel <= 0 {
		maxParallel = 1
	}
	rolloutConfigured := len(d.Get("rollout").([]interface{})) > 0
	if rolloutConfigured || maxParallel != 1 {
		if err := d.Set("rollout", []interface{}{map[string]interface{}{"max_parallel": maxParallel}}); err != nil {
			return err
		}
	} else if err := d.Set("rollout", nil); err != nil {
		return err
	}
	return nil
}

func resourceNixConfigDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	resp, err := api(meta).controller.DeleteNixConfigSpec(ctx, &pb.DeleteNixConfigSpecRequest{Name: d.Id()})
	if err != nil {
		if grpcNotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(fmt.Errorf("deleting NixConfig %s: %w", d.Id(), err))
	}
	if !resp.GetSuccess() {
		return diag.Errorf("deleting NixConfig %s: %s", d.Id(), resp.GetMessage())
	}
	d.SetId("")
	return nil
}

func nixConfigSpecJSON(d *schema.ResourceData) (string, error) {
	selectorRaw := d.Get("selector").([]interface{})
	if len(selectorRaw) != 1 || selectorRaw[0] == nil {
		return "", fmt.Errorf("selector must contain exactly one block")
	}
	selector, ok := selectorRaw[0].(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("selector has an invalid value")
	}
	nodeIDs := sortedStrings(selector["node_ids"])
	labels := sortedStrings(selector["labels"])
	datacenters := sortedStrings(selector["datacenters"])
	allNodes, _ := selector["all_nodes"].(bool)
	controllersOnly, _ := selector["controllers_only"].(bool)
	if len(nodeIDs) == 0 && len(labels) == 0 && len(datacenters) == 0 && !allNodes && !controllersOnly {
		return "", fmt.Errorf("selector must set node_ids, labels, datacenters, all_nodes, or controllers_only")
	}

	var params map[string]interface{}
	if err := json.Unmarshal([]byte(s(d, "params")), &params); err != nil {
		return "", fmt.Errorf("params must be a JSON object: %w", err)
	}
	if params == nil {
		return "", fmt.Errorf("params must be a JSON object")
	}

	spec := map[string]interface{}{
		"selector": map[string]interface{}{
			"nodeIds":         nodeIDs,
			"labels":          labels,
			"datacenters":     datacenters,
			"allNodes":        allNodes,
			"controllersOnly": controllersOnly,
		},
		"nix":         s(d, "nix"),
		"params":      params,
		"dependsOn":   sortedStrings(d.Get("depends_on_configs")),
		"secretFiles": nixConfigSecretNames(d),
	}

	ready := map[string]interface{}{"units": []string{}, "tcp": []int{}, "timeoutSeconds": 0}
	if raw := d.Get("ready").([]interface{}); len(raw) == 1 && raw[0] != nil {
		if block, ok := raw[0].(map[string]interface{}); ok {
			ready["units"] = sortedStrings(block["units"])
			ready["tcp"] = sortedInts(block["tcp"])
			ready["timeoutSeconds"], _ = block["timeout_seconds"].(int)
		}
	}
	spec["ready"] = ready

	maxParallel := 1
	if raw := d.Get("rollout").([]interface{}); len(raw) == 1 && raw[0] != nil {
		if block, ok := raw[0].(map[string]interface{}); ok {
			if value, ok := block["max_parallel"].(int); ok && value > 0 {
				maxParallel = value
			}
		}
	}
	spec["rollout"] = map[string]interface{}{"maxParallel": maxParallel}

	raw, err := json.Marshal(spec)
	if err != nil {
		return "", fmt.Errorf("serializing NixConfig spec: %w", err)
	}
	return string(raw), nil
}

func nixConfigSecrets(d *schema.ResourceData) []*pb.NixConfigSecretFile {
	raw, _ := d.Get("secret_files").(map[string]interface{})
	names := make([]string, 0, len(raw))
	for name := range raw {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]*pb.NixConfigSecretFile, 0, len(names))
	for _, name := range names {
		content, _ := raw[name].(string)
		out = append(out, &pb.NixConfigSecretFile{Name: name, Content: []byte(content)})
	}
	return out
}

func nixConfigSecretNames(d *schema.ResourceData) []string {
	raw, _ := d.Get("secret_files").(map[string]interface{})
	names := make([]string, 0, len(raw))
	for name := range raw {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func sortedStrings(raw interface{}) []string {
	var values []interface{}
	switch value := raw.(type) {
	case *schema.Set:
		values = value.List()
	case []interface{}:
		values = value
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if text, ok := value.(string); ok && text != "" {
			out = append(out, text)
		}
	}
	sort.Strings(out)
	return out
}

func sortedInts(raw interface{}) []int {
	var values []interface{}
	switch value := raw.(type) {
	case *schema.Set:
		values = value.List()
	case []interface{}:
		values = value
	}
	out := make([]int, 0, len(values))
	for _, value := range values {
		if number, ok := value.(int); ok {
			out = append(out, number)
		}
	}
	sort.Ints(out)
	return out
}

func uint64ToTerraformInt(value uint64) int {
	maxInt := int(^uint(0) >> 1)
	if value > uint64(maxInt) {
		return maxInt
	}
	return int(value) //nolint:gosec // bounded by the platform int maximum above
}

func waitForNixConfig(ctx context.Context, client pb.ControllerClient, name string, generation uint64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last string
	for {
		record, err := client.GetNixConfigSpec(ctx, &pb.GetNixConfigSpecRequest{Name: name})
		if err != nil {
			last = err.Error()
		} else {
			last = nixConfigStatusSummary(record)
			if err := nixConfigTerminalError(name, record, generation); err != nil {
				return err
			}
			if nixConfigAllApplied(record, generation) {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for NixConfig %s generation %d (%s)", name, generation, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func nixConfigAllApplied(record *pb.NixConfigSpecRecord, generation uint64) bool {
	if record == nil || record.GetGeneration() < generation {
		return false
	}
	for _, node := range record.GetNodes() {
		if node.GetPhase() != "applied" || node.GetObservedGeneration() < generation {
			return false
		}
	}
	return true
}

func nixConfigTerminalError(name string, record *pb.NixConfigSpecRecord, _ uint64) error {
	if record == nil {
		return nil
	}
	for _, node := range record.GetNodes() {
		switch node.GetPhase() {
		case "failed", "reverted", "conflict":
			return fmt.Errorf("NixConfig %s failed on node %s with phase %s: %s", name, node.GetNodeId(), node.GetPhase(), node.GetMessage())
		}
	}
	return nil
}

func nixConfigStatusSummary(record *pb.NixConfigSpecRecord) string {
	if record == nil {
		return "no record"
	}
	statuses := make([]string, 0, len(record.GetNodes()))
	for _, node := range record.GetNodes() {
		statuses = append(statuses, fmt.Sprintf("%s=%s@%d", node.GetNodeId(), node.GetPhase(), node.GetObservedGeneration()))
	}
	if len(statuses) == 0 {
		return fmt.Sprintf("generation %d has no selected nodes", record.GetGeneration())
	}
	return strings.Join(statuses, ", ")
}
