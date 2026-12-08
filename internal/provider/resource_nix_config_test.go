package provider

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	pb "github.com/kcorehypervisor/terraform-provider-kcore/api/controller"
)

func TestNixConfigSpecJSON(t *testing.T) {
	resource := resourceNixConfig()
	data := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{
		"name": "consul",
		"nix":  "{ params, ... }: { services.consul.enable = true; }",
		"selector": []interface{}{map[string]interface{}{
			"node_ids": []interface{}{"node-b", "node-a"},
			"labels":   []interface{}{"role=storage"},
		}},
		"params": `{"seed":{"fromNode":{"node":"node-a","fact":"host"}}}`,
		"depends_on_configs": []interface{}{
			"base", "network",
		},
		"ready": []interface{}{map[string]interface{}{
			"units":           []interface{}{"consul.service"},
			"tcp":             []interface{}{8500, 8301},
			"timeout_seconds": 300,
		}},
		"rollout": []interface{}{map[string]interface{}{
			"max_parallel": 2,
		}},
		"secret_files": map[string]interface{}{
			"token": "secret",
		},
	})

	raw, err := nixConfigSpecJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	var spec map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	selector := spec["selector"].(map[string]interface{})
	if got := interfaceStrings(selector["nodeIds"]); !reflect.DeepEqual(got, []string{"node-a", "node-b"}) {
		t.Fatalf("selector.nodeIds = %#v", got)
	}
	if got := interfaceStrings(spec["dependsOn"]); !reflect.DeepEqual(got, []string{"base", "network"}) {
		t.Fatalf("dependsOn = %#v", got)
	}
	if got := interfaceStrings(spec["secretFiles"]); !reflect.DeepEqual(got, []string{"token"}) {
		t.Fatalf("secretFiles = %#v", got)
	}
	ready := spec["ready"].(map[string]interface{})
	if ready["timeoutSeconds"] != float64(300) {
		t.Fatalf("ready.timeoutSeconds = %#v", ready["timeoutSeconds"])
	}
	rollout := spec["rollout"].(map[string]interface{})
	if rollout["maxParallel"] != float64(2) {
		t.Fatalf("rollout.maxParallel = %#v", rollout["maxParallel"])
	}
}

func TestNixConfigSpecRequiresASelector(t *testing.T) {
	resource := resourceNixConfig()
	data := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{
		"name":     "empty",
		"nix":      "{ ... }: {}",
		"selector": []interface{}{map[string]interface{}{}},
	})
	if _, err := nixConfigSpecJSON(data); err == nil {
		t.Fatal("empty selector was accepted")
	}
}

func TestRefreshNixConfigSpec(t *testing.T) {
	resource := resourceNixConfig()
	data := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{
		"name": "chrony",
		"nix":  "{ ... }: {}",
		"selector": []interface{}{map[string]interface{}{
			"node_ids": []interface{}{"old-node"},
		}},
	})
	spec := `{
		"selector":{"nodeIds":["node-a"],"labels":["role=ntp"],"datacenters":[],"allNodes":false,"controllersOnly":false},
		"nix":"{ params, ... }: { services.chrony.enable = true; }",
		"params":{"server":"192.168.40.1"},
		"dependsOn":["base-network"],
		"ready":{"units":["chronyd.service"],"tcp":[],"timeoutSeconds":300},
		"rollout":{"maxParallel":2},
		"secretFiles":[]
	}`
	if err := refreshNixConfigSpec(data, spec); err != nil {
		t.Fatal(err)
	}
	if got := data.Get("nix").(string); got != "{ params, ... }: { services.chrony.enable = true; }" {
		t.Fatalf("nix = %q", got)
	}
	selector := data.Get("selector").([]interface{})[0].(map[string]interface{})
	if got := sortedStrings(selector["node_ids"]); !reflect.DeepEqual(got, []string{"node-a"}) {
		t.Fatalf("selector.node_ids = %#v", got)
	}
	if got := data.Get("depends_on_configs").(*schema.Set).List(); !reflect.DeepEqual(got, []interface{}{"base-network"}) {
		t.Fatalf("depends_on_configs = %#v", got)
	}
	ready := data.Get("ready").([]interface{})[0].(map[string]interface{})
	if ready["timeout_seconds"] != 300 {
		t.Fatalf("ready.timeout_seconds = %#v", ready["timeout_seconds"])
	}
	rollout := data.Get("rollout").([]interface{})[0].(map[string]interface{})
	if rollout["max_parallel"] != 2 {
		t.Fatalf("rollout.max_parallel = %#v", rollout["max_parallel"])
	}
}

func TestNixConfigWaitState(t *testing.T) {
	record := &pb.NixConfigSpecRecord{
		Generation: 2,
		Nodes: []*pb.NixConfigNodeStatus{
			{NodeId: "node-a", Phase: "applied", ObservedGeneration: 2},
			{NodeId: "node-b", Phase: "building", ObservedGeneration: 1},
		},
	}
	if nixConfigAllApplied(record, 2) {
		t.Fatal("building node made the rollout ready")
	}
	record.Nodes[1].Phase = "applied"
	record.Nodes[1].ObservedGeneration = 2
	if !nixConfigAllApplied(record, 2) {
		t.Fatal("all applied nodes did not make the rollout ready")
	}
	record.Nodes[1].Phase = "failed"
	record.Nodes[1].ObservedGeneration = 0
	record.Nodes[1].Message = "Nix evaluation failed"
	if err := nixConfigTerminalError("consul", record, 2); err == nil {
		t.Fatal("failed phase was not terminal")
	}
}

func TestNixConfigIsRegistered(t *testing.T) {
	if _, ok := New().ResourcesMap["kcore_nix_config"]; !ok {
		t.Fatal("kcore_nix_config is not registered")
	}
}

func interfaceStrings(raw interface{}) []string {
	items, _ := raw.([]interface{})
	out := make([]string, 0, len(items))
	for _, item := range items {
		if value, ok := item.(string); ok {
			out = append(out, value)
		}
	}
	return out
}
