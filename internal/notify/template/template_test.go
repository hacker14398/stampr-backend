package template_test

import (
	"strings"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/notify/template"
)

func TestLookupOTPSignup(t *testing.T) {
	tmpl, err := template.Lookup(template.OTPSignup)
	if err != nil {
		t.Fatal(err)
	}
	if tmpl.Variables[0] != "otp" {
		t.Fatalf("vars: %v", tmpl.Variables)
	}
}

func TestRender(t *testing.T) {
	got := template.Render("Code {{otp}} for {{country}}", map[string]string{
		"otp": "123456", "country": "FRA",
	})
	want := "Code 123456 for FRA"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRegistryMSG91FlowID(t *testing.T) {
	reg := template.NewRegistry(map[template.Key]string{
		template.OTPSignup: "flow-abc",
	})
	id, err := reg.MSG91FlowID(template.OTPSignup)
	if err != nil || id != "flow-abc" {
		t.Fatalf("got %q, %v", id, err)
	}
	if _, err := reg.MSG91FlowID(template.PaymentReceived); err == nil {
		t.Fatal("expected error for unconfigured template")
	}
}

func TestRegistryPreview(t *testing.T) {
	reg := template.NewRegistry(nil)
	msg, err := reg.Preview(template.OTPSignup, map[string]string{"otp": "654321"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "654321") {
		t.Fatalf("preview not rendered: %q", msg)
	}
}

func TestAllSMSCount(t *testing.T) {
	if len(template.AllSMS()) != 7 {
		t.Fatalf("expected 7 sms templates, got %d", len(template.AllSMS()))
	}
}
