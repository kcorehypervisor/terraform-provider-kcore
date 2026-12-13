package provider

import (
	"testing"

	pb "github.com/kcorehypervisor/terraform-provider-kcore/api/controller"
)

func TestMailWaitFailsFastWithoutASecret(t *testing.T) {
	status := &pb.MailServerStatus{Phase: "pending", Message: "admin secret not set"}
	if err := mailTerminalError("mx", status, 1); err == nil {
		t.Fatal("a server with no admin secret must not sit in wait_for_ready")
	}
	if mailIsReady(status, 1) {
		t.Fatal("pending is not ready")
	}
}

func TestMailWaitFailsOnPhaseFailed(t *testing.T) {
	status := &pb.MailServerStatus{
		Phase:          "failed",
		Message:        "rebuild failed",
		AdminSecretSet: true,
	}
	if err := mailTerminalError("mx", status, 2); err == nil {
		t.Fatal("phase failed is terminal")
	}
}

func TestMailWaitReadyRequiresThisGeneration(t *testing.T) {
	old := &pb.MailServerStatus{Phase: "ready", AdminSecretSet: true, ObservedGeneration: 1}
	if err := mailTerminalError("mx", old, 2); err != nil {
		t.Fatalf("an older ready generation is not terminal: %v", err)
	}
	if mailIsReady(old, 2) {
		t.Fatal("observed generation 1 is not generation 2")
	}
	current := &pb.MailServerStatus{Phase: "ready", AdminSecretSet: true, ObservedGeneration: 2}
	if !mailIsReady(current, 2) {
		t.Fatal("generation 2 ready should finish the wait")
	}
}
