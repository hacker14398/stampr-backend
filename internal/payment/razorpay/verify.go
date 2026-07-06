// Package razorpay is the live Razorpay payment gateway adapter. Signature
// verification (this file) is pure HMAC and fully implemented; order creation
// via the Razorpay SDK is a follow-up behind the payment.Gateway interface.
package razorpay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// Sign returns the lowercase-hex HMAC-SHA256 of payload under secret. This is
// the signing primitive Razorpay uses for both the Checkout handshake and
// webhook signatures (spec §7.2).
func Sign(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyPaymentSignature checks the Checkout handshake signature: an HMAC over
// "<orderID>|<paymentID>" (spec §7.2). Constant-time comparison.
func VerifyPaymentSignature(orderID, paymentID, signature, secret string) bool {
	expected := Sign(orderID+"|"+paymentID, secret)
	return hmac.Equal([]byte(expected), []byte(signature))
}

// VerifyWebhookSignature checks the webhook signature: an HMAC over the raw
// request body bytes (spec §7.2). Must be called on the raw bytes, never
// re-serialized JSON.
func VerifyWebhookSignature(rawBody []byte, signature, secret string) bool {
	expected := Sign(string(rawBody), secret)
	return hmac.Equal([]byte(expected), []byte(signature))
}
