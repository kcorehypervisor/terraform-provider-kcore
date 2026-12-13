package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	pb "github.com/kcorehypervisor/terraform-provider-kcore/api/controller"
)

func resourceMailServer() *schema.Resource {
	return &schema.Resource{
		Description: "Mail server (`kind: MailServer`): Stalwart on one kcoreOS node. Domains, accounts and DKIM keys stay in Stalwart; this resource owns the listeners, ACME settings and the admin secret path. " +
			"Apply rebuilds NixOS on the named node. `admin_secret` is write-only and never returned by Read.",
		CreateContext: resourceMailServerUpsert,
		ReadContext:   resourceMailServerRead,
		UpdateContext: resourceMailServerUpsert,
		DeleteContext: resourceMailServerDelete,
		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(30 * time.Minute),
			Update: schema.DefaultTimeout(30 * time.Minute),
		},
		Schema: map[string]*schema.Schema{
			"name": {Type: schema.TypeString, Required: true, ForceNew: true, Description: "MailServer name (`metadata.name`)."},
			"spec": ingressSpecSchema("The `spec` of a MailServer as JSON: `node`, `hostname`, optional `extraHostnames`, `acme.email`, optional `acme.staging`, optional `httpPort`, optional `manageSieve`."),
			"admin_secret": {
				Type:        schema.TypeString,
				Optional:    true,
				Sensitive:   true,
				Description: "Password or hash for the Stalwart fallback `admin` account. Written to `/etc/kcore/mail/admin-secret` on the node. Omit on a later apply to leave the file alone. Apply fails until this is set, and the MailServer stays in state so the next apply can supply it.",
			},
			"wait_for_ready": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "Wait until the mail server reports ready before apply returns.",
			},
			"generation":     {Type: schema.TypeInt, Computed: true},
			"phase":          {Type: schema.TypeString, Computed: true, Description: "pending, applying, ready, degraded, or failed."},
			"status_message": {Type: schema.TypeString, Computed: true},
			"admin_secret_set": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Whether the controller has written an admin secret to the node.",
			},
			"stalwart_active": {Type: schema.TypeBool, Computed: true},
			"nginx_active":    {Type: schema.TypeBool, Computed: true},
		},
	}
}

func resourceMailServerUpsert(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client := api(meta).controller
	name := strings.TrimSpace(s(d, "name"))
	specJSON := s(d, "spec")
	if _, err := ingressSpecObject(specJSON); err != nil {
		return diag.FromErr(err)
	}
	req := &pb.CreateMailServerRequest{
		Name:     name,
		SpecJson: specJSON,
	}
	// The secret stays in config. Sending it on every apply makes the controller
	// treat the password as new. Send it only when this resource is created or
	// the operator changed the value.
	if d.IsNewResource() || d.HasChange("admin_secret") {
		if secret := s(d, "admin_secret"); secret != "" {
			req.AdminSecret = []byte(secret)
		}
	}
	resp, err := client.CreateMailServer(ctx, req)
	if err != nil {
		return diag.FromErr(fmt.Errorf("applying mail server %s: %w", name, err))
	}
	if !resp.GetSuccess() {
		return diag.Errorf("applying mail server %s: the controller did not accept it", name)
	}
	d.SetId(name)
	if b(d, "wait_for_ready") && resp.GetAction() != pb.ApplyAction_APPLY_ACTION_UNCHANGED {
		timeout := d.Timeout(schema.TimeoutUpdate)
		if d.IsNewResource() {
			timeout = d.Timeout(schema.TimeoutCreate)
		}
		if err := waitForMailServer(ctx, client, name, resp.GetServer().GetGeneration(), timeout); err != nil {
			return diag.FromErr(err)
		}
	}
	return resourceMailServerRead(ctx, d, meta)
}

func waitForMailServer(ctx context.Context, client pb.ControllerClient, name string, generation int64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last string
	for {
		resp, err := client.GetMailServer(ctx, &pb.GetMailServerRequest{Name: name})
		if err != nil {
			last = err.Error()
		} else {
			status := resp.GetServer().GetStatus()
			last = fmt.Sprintf("phase %s, observed generation %d of %d: %s", status.GetPhase(), status.GetObservedGeneration(), generation, status.GetMessage())
			if err := mailTerminalError(name, status, generation); err != nil {
				return err
			}
			if mailIsReady(status, generation) {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for mail server %s to be ready (%s)", name, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
}

// mailTerminalError is a finished failure. A missing secret is terminal so
// apply does not sit in wait_for_ready for half an hour.
func mailTerminalError(name string, status *pb.MailServerStatus, _ int64) error {
	if status.GetPhase() == "failed" {
		return fmt.Errorf("mail server %s failed: %s", name, status.GetMessage())
	}
	if !status.GetAdminSecretSet() {
		detail := status.GetMessage()
		if detail == "" {
			detail = "admin secret is not set"
		}
		return fmt.Errorf("mail server %s needs admin_secret before it can become ready: %s", name, detail)
	}
	return nil
}

func mailIsReady(status *pb.MailServerStatus, generation int64) bool {
	return status.GetAdminSecretSet() && status.GetPhase() == "ready" && status.GetObservedGeneration() >= generation
}

func resourceMailServerRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	resp, err := api(meta).controller.GetMailServer(ctx, &pb.GetMailServerRequest{Name: d.Id()})
	if err != nil {
		if grpcNotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}
	server := resp.GetServer()
	if server == nil || server.GetName() == "" {
		d.SetId("")
		return nil
	}
	d.Set("name", server.GetName())
	// The controller fills defaults (httpPort, manageSieve, acme.staging).
	// Writing that JSON back into state drifts from a config that omitted them.
	d.Set("generation", server.GetGeneration())
	status := server.GetStatus()
	d.Set("phase", status.GetPhase())
	d.Set("status_message", status.GetMessage())
	d.Set("admin_secret_set", status.GetAdminSecretSet())
	d.Set("stalwart_active", status.GetStalwartActive())
	d.Set("nginx_active", status.GetNginxActive())
	// admin_secret is write-only: never overwrite from the API.
	return nil
}

func resourceMailServerDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	_, err := api(meta).controller.DeleteMailServer(ctx, &pb.DeleteMailServerRequest{Name: d.Id()})
	if err != nil && !grpcNotFound(err) {
		return diag.FromErr(fmt.Errorf("deleting mail server %s: %w", d.Id(), err))
	}
	d.SetId("")
	return nil
}

func dataSourceMailServers() *schema.Resource {
	return listDataSource(
		"List mail servers.",
		"servers",
		[]listField{
			{"name", schema.TypeString}, {"generation", schema.TypeInt},
			{"phase", schema.TypeString}, {"message", schema.TypeString},
			{"admin_secret_set", schema.TypeBool},
		},
		nil,
		func(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
			resp, err := api(meta).controller.ListMailServers(ctx, &pb.ListMailServersRequest{})
			if err != nil {
				return diag.FromErr(err)
			}
			rows := make([]map[string]interface{}, 0, len(resp.GetServers()))
			for _, s := range resp.GetServers() {
				rows = append(rows, map[string]interface{}{
					"name": s.GetName(), "generation": int(s.GetGeneration()),
					"phase": s.GetStatus().GetPhase(), "message": s.GetStatus().GetMessage(),
					"admin_secret_set": s.GetStatus().GetAdminSecretSet(),
				})
			}
			return setListRows(d, "mail-servers", "servers", rows)
		},
	)
}
