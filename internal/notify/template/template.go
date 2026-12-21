// Package template is the centralized catalog of outbound message templates
// (SMS v1; email keys reserved). App code references logical Keys; adapters
// resolve provider-specific flow/template IDs from the registry (spec §7.3).
package template

import (
	"fmt"
	"strings"
)

// Key is a stable logical template identifier used across the codebase.
type Key string

// SMS template keys (DLT-registered in production — spec §7.3).
const (
	OTPSignup         Key = "otp_signup"
	OTPPasswordChange Key = "otp_password_change"
	AppStatusUpdate   Key = "app_status_update"
	AddlInfoRequest   Key = "addl_info_request"
	PaymentReceived   Key = "payment_received"
	PassportExpiry    Key = "passport_expiry" // #nosec G101 -- template key, not a credential
	RefundProcessed   Key = "refund_processed"
)

// Channel identifies the delivery channel a template supports.
type Channel string

const (
	ChannelSMS Channel = "sms"
)

// SMSTemplate describes one DLT-registered SMS template.
type SMSTemplate struct {
	Key         Key
	Channel     Channel
	Variables   []string // required placeholder names without braces
	PreviewText string   // dev/fake preview; must match DLT-approved wording
}

// catalog is the in-repo source of truth for template metadata (spec §7.3).
var catalog = map[Key]SMSTemplate{
	OTPSignup: {
		Key:         OTPSignup,
		Channel:     ChannelSMS,
		Variables:   []string{"otp"},
		PreviewText: "{{otp}} is your OTP for VisaPortal signup. Valid for 10 min. Don't share.",
	},
	OTPPasswordChange: {
		Key:         OTPPasswordChange,
		Channel:     ChannelSMS,
		Variables:   []string{"otp"},
		PreviewText: "{{otp}} is your OTP for password change on VisaPortal. Valid for 10 min.",
	},
	AppStatusUpdate: {
		Key:         AppStatusUpdate,
		Channel:     ChannelSMS,
		Variables:   []string{"country", "status"},
		PreviewText: "Your visa application for {{country}} is now: {{status}}. View details on VisaPortal.",
	},
	AddlInfoRequest: {
		Key:         AddlInfoRequest,
		Channel:     ChannelSMS,
		Variables:   []string{"country"},
		PreviewText: "Action required on your {{country}} visa application. Please log in to VisaPortal.",
	},
	PaymentReceived: {
		Key:         PaymentReceived,
		Channel:     ChannelSMS,
		Variables:   []string{"amount", "country", "booking_id"},
		PreviewText: "Payment of ₹{{amount}} received for your {{country}} visa application. Booking #{{booking_id}}.",
	},
	PassportExpiry: {
		Key:         PassportExpiry,
		Channel:     ChannelSMS,
		Variables:   []string{"days"},
		PreviewText: "Your passport expires in {{days}} days. Most visas require 6 months validity. — VisaPortal.",
	},
	RefundProcessed: {
		Key:         RefundProcessed,
		Channel:     ChannelSMS,
		Variables:   []string{"amount", "country"},
		PreviewText: "Refund of ₹{{amount}} processed for your {{country}} visa application.",
	},
}

// AllSMS returns every registered SMS template.
func AllSMS() []SMSTemplate {
	out := make([]SMSTemplate, 0, len(catalog))
	for _, k := range []Key{
		OTPSignup, OTPPasswordChange, AppStatusUpdate, AddlInfoRequest,
		PaymentReceived, PassportExpiry, RefundProcessed,
	} {
		out = append(out, catalog[k])
	}
	return out
}

// Lookup returns the SMS template for key.
func Lookup(key Key) (SMSTemplate, error) {
	t, ok := catalog[key]
	if !ok {
		return SMSTemplate{}, fmt.Errorf("unknown template key %q", key)
	}
	return t, nil
}

// Render substitutes {{var}} placeholders in preview text.
func Render(preview string, vars map[string]string) string {
	out := preview
	for name, value := range vars {
		out = strings.ReplaceAll(out, "{{"+name+"}}", value)
	}
	return out
}

// EnvVarForKey returns the env override name for a template's MSG91 flow id.
// e.g. otp_signup → MSG91_FLOW_OTP_SIGNUP
func EnvVarForKey(key Key) string {
	return "MSG91_FLOW_" + strings.ToUpper(string(key))
}
