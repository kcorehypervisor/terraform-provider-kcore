package provider

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/kcorehypervisor/terraform-provider-kcore/api/controller"
	nodepb "github.com/kcorehypervisor/terraform-provider-kcore/api/node"
)

func resourceNode() *schema.Resource {
	return &schema.Resource{
		Description: "Install a node from the live ISO (`kctl node install`). " +
			"Set bootstrap on the first controller. Other nodes set join_controller to that node's controller_address so Terraform creates the bootstrap node first. " +
			"When this node runs a controller, apply waits until that node's controller accepts RPCs. The install RPC returns when the script starts, and the script reboots the machine. " +
			"Destroy drops Terraform state and leaves the installed disk in place.",
		DeprecationMessage: "Use kcore_cluster node blocks instead. kcore_node still works.",
		CreateContext:      resourceNodeCreate,
		ReadContext:        resourceNodeRead,
		UpdateContext:      resourceNodeUpdate,
		DeleteContext:      resourceNodeDelete,
		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(30 * time.Minute),
		},
		Schema: map[string]*schema.Schema{
			"address": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "Live installer address. Port defaults to 9091.",
			},
			"os_disk": {
				Type:     schema.TypeString,
				Required: true,
				ForceNew: true,
			},
			"data_disk": {
				Type:     schema.TypeList,
				Optional: true,
				ForceNew: true,
				Elem:     &schema.Schema{Type: schema.TypeString},
			},
			"certs_dir": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "Directory produced by kcore_cluster.",
			},
			"bootstrap": {
				Type:        schema.TypeBool,
				Optional:    true,
				ForceNew:    true,
				Description: "Install this node as the first controller. It does not join an existing controller.",
			},
			"run_controller": {
				Type:        schema.TypeBool,
				Optional:    true,
				ForceNew:    true,
				Description: "Run a controller on this node. Implied by bootstrap. Additional controllers must also set join_controller.",
			},
			"join_controller": {
				Type:        schema.TypeString,
				Optional:    true,
				ForceNew:    true,
				Description: "Controller host:9090 to join. Set this to the bootstrap node's controller_address. Required unless bootstrap is true.",
			},
			"storage_backend": {
				Type:         schema.TypeString,
				Optional:     true,
				ForceNew:     true,
				Default:      "filesystem",
				ValidateFunc: validation.StringInSlice([]string{"filesystem", "lvm", "zfs", "ceph"}, false),
			},
			"dc_id": {
				Type:     schema.TypeString,
				Optional: true,
				Default:  "DC1",
			},
			"hostname": {
				Type:     schema.TypeString,
				Optional: true,
				ForceNew: true,
			},
			"node_id": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
			},
			"disable_vxlan": {
				Type:     schema.TypeBool,
				Optional: true,
				ForceNew: true,
			},
			"insecure": {
				Type:        schema.TypeBool,
				Optional:    true,
				ForceNew:    true,
				Default:     true,
				Description: "Dial the live installer without TLS. The ISO agent has no cluster certificate yet.",
			},
			"management": {
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Description: "Management-plane bind configuration. Mutable on agent-only nodes; refused on controllers.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"address": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: "IPv4 address for node-agent, controller, dashboard, CRL and metrics. Empty means all interfaces.",
						},
					},
				},
			},
			"ssh": {
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Description: "SSH daemon configuration for the node. Mutable in place.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"listen_addresses": {
							Type:        schema.TypeList,
							Optional:    true,
							Elem:        &schema.Schema{Type: schema.TypeString},
							Description: "IPv4 addresses sshd listens on. Empty means all interfaces.",
						},
						"authorized_keys": {
							Type:        schema.TypeList,
							Optional:    true,
							Elem:        &schema.Schema{Type: schema.TypeString},
							Description: "OpenSSH public keys for root.",
						},
						"password_authentication": {
							Type:        schema.TypeBool,
							Optional:    true,
							Default:     true,
							Description: "Allow root password authentication over SSH.",
						},
					},
				},
			},
			"network": {
				Type:        schema.TypeList,
				Optional:    true,
				MaxItems:    1,
				Description: "Static network interface configuration for the node. Mutable in place.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"interfaces": {
							Type:        schema.TypeList,
							Optional:    true,
							Description: "Static IPv4 CIDR addresses per kernel interface.",
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"name": {
										Type:        schema.TypeString,
										Required:    true,
										Description: "Kernel interface name, e.g. enp2s0f1np1.",
									},
									"addresses": {
										Type:        schema.TypeList,
										Optional:    true,
										Elem:        &schema.Schema{Type: schema.TypeString},
										Description: "Static IPv4 CIDRs, e.g. 10.10.5.2/24.",
									},
								},
							},
						},
					},
				},
			},
			"controller_address": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "host:9090 for this node's controller. Joiners reference the bootstrap node's controller_address.",
			},
			"luks_method": {
				Type:     schema.TypeString,
				Computed: true,
			},
			"message": {
				Type:     schema.TypeString,
				Computed: true,
			},
		},
	}
}

func resourceNodeCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	bootstrap := b(d, "bootstrap")
	runController := bootstrap || b(d, "run_controller")
	join := strings.TrimSpace(s(d, "join_controller"))
	if bootstrap && join != "" {
		return diag.FromErr(fmt.Errorf("bootstrap node does not set join_controller"))
	}
	if !bootstrap && join == "" {
		return diag.FromErr(fmt.Errorf("join_controller is required unless bootstrap is true"))
	}
	dir := s(d, "certs_dir")
	addr := s(d, "address")
	if !strings.Contains(addr, ":") {
		addr = addr + ":9091"
	}
	host := hostFromAddress(addr)
	nodeID := strings.TrimSpace(s(d, "node_id"))
	if nodeID == "" {
		nodeID = "kcore-node-" + host
	}

	caPEM, err := readPEM(dir, "ca.crt")
	if err != nil {
		return diag.FromErr(err)
	}
	var nodeCert, nodeKey, ctrlCert, ctrlKey, subCert, subKey string
	if runController {
		ctrlCert, ctrlKey, err = signHostLeaf(dir, "kcore-controller-"+host, host, true, true)
		if err != nil {
			return diag.FromErr(fmt.Errorf("controller certificate: %w", err))
		}
		nodeCert, nodeKey, err = signHostLeaf(dir, "kcore-node-"+host, host, true, true)
		if err != nil {
			return diag.FromErr(fmt.Errorf("node certificate: %w", err))
		}
		subCert, err = readPEM(dir, "sub-ca.crt")
		if err != nil {
			return diag.FromErr(err)
		}
		subKey, err = readPEM(dir, "sub-ca.key")
		if err != nil {
			return diag.FromErr(err)
		}
	} else {
		issued, err := api(meta).controller.IssueNodeBootstrapCert(ctx, &pb.IssueNodeBootstrapCertRequest{
			NodeId:   nodeID,
			NodeHost: host,
		})
		if err != nil {
			return diag.FromErr(fmt.Errorf("issue node bootstrap cert: %w", err))
		}
		if err := fail(issued.Success, issued.Message); err != nil {
			return diag.FromErr(err)
		}
		nodeCert, nodeKey = issued.CertPem, issued.KeyPem
	}

	if !b(d, "insecure") {
		return diag.FromErr(fmt.Errorf("TLS to the live installer is not implemented; set insecure = true"))
	}
	conn, err := grpc.NewClient(dialTarget(addr), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return diag.FromErr(fmt.Errorf("dial installer %s: %w", addr, err))
	}
	defer func() { _ = conn.Close() }()

	backend := nodepb.StorageBackendType_STORAGE_BACKEND_TYPE_FILESYSTEM
	switch s(d, "storage_backend") {
	case "lvm":
		backend = nodepb.StorageBackendType_STORAGE_BACKEND_TYPE_LVM
	case "zfs":
		backend = nodepb.StorageBackendType_STORAGE_BACKEND_TYPE_ZFS
	case "ceph":
		backend = nodepb.StorageBackendType_STORAGE_BACKEND_TYPE_CEPH
	}

	var controllers []string
	if join != "" {
		controllers = []string{join}
	}
	resp, err := nodepb.NewNodeAdminClient(conn).InstallToDisk(ctx, &nodepb.InstallToDiskRequest{
		OsDisk:            s(d, "os_disk"),
		DataDisks:         strList(d, "data_disk"),
		Controller:        join,
		Controllers:       controllers,
		RunController:     runController,
		CaCertPem:         caPEM,
		NodeCertPem:       nodeCert,
		NodeKeyPem:        nodeKey,
		ControllerCertPem: ctrlCert,
		ControllerKeyPem:  ctrlKey,
		SubCaCertPem:      subCert,
		SubCaKeyPem:       subKey,
		DataDiskMode:      s(d, "storage_backend"),
		StorageBackend:    backend,
		DisableVxlan:      b(d, "disable_vxlan"),
		DcId:              s(d, "dc_id"),
		Hostname:          s(d, "hostname"),
		NodeId:            nodeID,
		Management:        buildNodeManagementConfig(d),
	})
	if err != nil {
		return diag.FromErr(fmt.Errorf("install to disk: %w", err))
	}
	if !resp.Accepted {
		return diag.FromErr(fmt.Errorf("install refused: %s", resp.Message))
	}
	controllerAddr := join
	if runController {
		controllerAddr = host + ":9090"
	}
	if installWaitsForController(runController) {
		if err := waitForController(ctx, controllerAddr, dir); err != nil {
			return diag.FromErr(fmt.Errorf("installer accepted node %s; controller %s did not become ready: %w", nodeID, controllerAddr, err))
		}
	}
	d.SetId(nodeID)
	d.Set("node_id", nodeID)
	d.Set("controller_address", controllerAddr)
	d.Set("luks_method", resp.LuksMethod)
	d.Set("message", resp.Message)
	return nil
}

// installWaitsForController is true for the bootstrap controller and for
// every additional controller. Agent-only nodes have no controller to dial.
// InstallToDisk returns as soon as the script is running; a joining
// controller used to be stored at that moment, including when the script
// later failed.
func installWaitsForController(runController bool) bool {
	return runController
}

func waitForController(ctx context.Context, addr, dir string) error {
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "kctl.crt"), filepath.Join(dir, "kctl.key"))
	if err != nil {
		return fmt.Errorf("load kctl certificate: %w", err)
	}
	caPEM, err := os.ReadFile(filepath.Join(dir, "ca.crt")) //nolint:gosec // dir is the operator-chosen certificate directory
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return fmt.Errorf("parse ca.crt")
	}
	creds := credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   hostFromAddress(addr),
		MinVersion:   tls.VersionTLS12,
	})
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var last error
	for {
		err := probeController(ctx, addr, creds)
		if err == nil {
			return nil
		}
		last = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (last dial: %w)", ctx.Err(), last)
		case <-ticker.C:
		}
	}
}

// probeController connects and asks for cluster health, waiting up to five
// seconds for the connection. grpc.NewClient connects lazily, so the wait is
// WaitForReady on the call.
func probeController(ctx context.Context, addr string, creds credentials.TransportCredentials) error {
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := grpc.NewClient(dialTarget(addr), grpc.WithTransportCredentials(creds))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	_, err = pb.NewControllerClient(conn).GetClusterHealth(dialCtx, &pb.GetClusterHealthRequest{}, grpc.WaitForReady(true))
	return err
}

func resourceNodeRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	_ = ctx
	_ = meta
	return nil
}

func resourceNodeUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	specJSON, err := buildNodeSpecJSON(d)
	if err != nil {
		return diag.FromErr(fmt.Errorf("build node spec: %w", err))
	}
	client := api(meta).controller
	planResp, err := client.PlanNodeSpec(ctx, &pb.PlanNodeSpecRequest{
		NodeId:   d.Id(),
		SpecJson: specJSON,
	})
	if err != nil {
		return diag.FromErr(fmt.Errorf("plan node spec: %w", err))
	}
	if !planResp.Ok || len(planResp.RefusedFields) > 0 {
		return diag.FromErr(fmt.Errorf("node spec update refused (%s): %s", strings.Join(planResp.RefusedFields, ", "), planResp.Message))
	}
	if planResp.Action == pb.ApplyAction_APPLY_ACTION_UNCHANGED {
		return nil
	}
	applyResp, err := client.ApplyNodeSpec(ctx, &pb.ApplyNodeSpecRequest{
		NodeId:   d.Id(),
		SpecJson: specJSON,
	})
	if err != nil {
		return diag.FromErr(fmt.Errorf("apply node spec: %w", err))
	}
	if applyResp.Message != "" {
		_ = d.Set("message", applyResp.Message)
	}
	return nil
}

func buildNodeManagementConfig(d *schema.ResourceData) *nodepb.NodeManagementConfig {
	mgmtList, _ := d.Get("management").([]interface{})
	sshList, _ := d.Get("ssh").([]interface{})
	netList, _ := d.Get("network").([]interface{})
	if len(mgmtList) == 0 && len(sshList) == 0 && len(netList) == 0 {
		return nil
	}
	cfg := &nodepb.NodeManagementConfig{}
	if len(mgmtList) > 0 {
		if m, ok := mgmtList[0].(map[string]interface{}); ok {
			if addr, ok := m["address"].(string); ok {
				cfg.ManagementAddress = strings.TrimSpace(addr)
			}
		}
	}
	if len(sshList) > 0 {
		if m, ok := sshList[0].(map[string]interface{}); ok {
			cfg.SshListenAddresses = rawStringSlice(m["listen_addresses"])
			cfg.SshAuthorizedKeys = rawStringSlice(m["authorized_keys"])
			if v, ok := m["password_authentication"].(bool); ok {
				cfg.SshPasswordAuthentication = &v
			}
		}
	}
	if len(netList) > 0 {
		if m, ok := netList[0].(map[string]interface{}); ok {
			if ifaces, ok := m["interfaces"].([]interface{}); ok {
				for _, raw := range ifaces {
					im, ok := raw.(map[string]interface{})
					if !ok {
						continue
					}
					name, _ := im["name"].(string)
					cidrs := rawStringSlice(im["addresses"])
					if name != "" {
						cfg.Interfaces = append(cfg.Interfaces, &nodepb.InterfaceAddress{
							Name:  name,
							Cidrs: cidrs,
						})
					}
				}
			}
		}
	}
	return cfg
}

func buildNodeSpecJSON(d *schema.ResourceData) (string, error) {
	runController := b(d, "bootstrap") || b(d, "run_controller")
	join := strings.TrimSpace(s(d, "join_controller"))
	joinList := []string{}
	if join != "" {
		joinList = []string{join}
	}
	spec := map[string]interface{}{
		"dcId": s(d, "dc_id"),
		"controller": map[string]interface{}{
			"run":  runController,
			"join": joinList,
		},
		"storage": map[string]interface{}{
			"backend": s(d, "storage_backend"),
		},
	}
	if h := strings.TrimSpace(s(d, "hostname")); h != "" {
		spec["hostname"] = h
	}
	disks := map[string]interface{}{}
	if osDisk := strings.TrimSpace(s(d, "os_disk")); osDisk != "" {
		disks["osDisk"] = osDisk
	}
	if dataDisks := strList(d, "data_disk"); len(dataDisks) > 0 {
		disks["dataDisks"] = dataDisks
	}
	if len(disks) > 0 {
		spec["disks"] = disks
	}
	if mgmt := buildNodeManagementConfig(d); mgmt != nil {
		if mgmt.ManagementAddress != "" {
			spec["management"] = map[string]interface{}{
				"address": mgmt.ManagementAddress,
			}
		}
		if len(mgmt.SshListenAddresses) > 0 || len(mgmt.SshAuthorizedKeys) > 0 || mgmt.SshPasswordAuthentication != nil {
			sshMap := map[string]interface{}{}
			if len(mgmt.SshListenAddresses) > 0 {
				sshMap["listenAddresses"] = mgmt.SshListenAddresses
			}
			if len(mgmt.SshAuthorizedKeys) > 0 {
				sshMap["authorizedKeys"] = mgmt.SshAuthorizedKeys
			}
			if mgmt.SshPasswordAuthentication != nil {
				sshMap["passwordAuthentication"] = *mgmt.SshPasswordAuthentication
			}
			spec["ssh"] = sshMap
		}
		if len(mgmt.Interfaces) > 0 {
			ifaces := make([]map[string]interface{}, 0, len(mgmt.Interfaces))
			for _, iface := range mgmt.Interfaces {
				ifaces = append(ifaces, map[string]interface{}{
					"name":      iface.Name,
					"addresses": iface.Cidrs,
				})
			}
			spec["network"] = map[string]interface{}{
				"interfaces": ifaces,
			}
		}
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func rawStringSlice(v interface{}) []string {
	items, ok := v.([]interface{})
	if !ok || len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if str, ok := item.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

func resourceNodeDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	_ = ctx
	_ = meta
	d.SetId("")
	return diag.Diagnostics{{
		Severity: diag.Warning,
		Summary:  "Node was removed from Terraform state only",
		Detail:   "The installed disk was not wiped. The node stays on the cluster until it is removed there.",
	}}
}
