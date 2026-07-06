package razorpay

import "testing"

// TestSignKnownVector guards the HMAC-SHA256 primitive against algorithm drift
// using the canonical RFC-style vector (key="key", the pangram message).
func TestSignKnownVector(t *testing.T) {
	got := Sign("The quick brown fox jumps over the lazy dog", "key")
	const want = "f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8"
	if got != want {
		t.Fatalf("Sign = %s, want %s", got, want)
	}
}

func TestVerifyPaymentSignature(t *testing.T) {
	const secret = "test-secret"
	orderID, paymentID := "order_abc", "pay_xyz"
	sig := Sign(orderID+"|"+paymentID, secret)

	if !VerifyPaymentSignature(orderID, paymentID, sig, secret) {
		t.Fatal("valid payment signature rejected")
	}
	// Wrong signature, wrong secret, and tampered ids must all fail.
	if VerifyPaymentSignature(orderID, paymentID, "deadbeef", secret) {
		t.Fatal("bad signature accepted")
	}
	if VerifyPaymentSignature(orderID, paymentID, sig, "other-secret") {
		t.Fatal("signature accepted under wrong secret")
	}
	if VerifyPaymentSignature(orderID, "pay_tampered", sig, secret) {
		t.Fatal("signature accepted for tampered payment id")
	}
}

func TestVerifyWebhookSignature(t *testing.T) {
	const secret = "webhook-secret"
	body := []byte(`{"event":"payment.captured"}`)
	sig := Sign(string(body), secret)

	if !VerifyWebhookSignature(body, sig, secret) {
		t.Fatal("valid webhook signature rejected")
	}
	if VerifyWebhookSignature(body, sig, "other-secret") {
		t.Fatal("webhook signature accepted under wrong secret")
	}
	if VerifyWebhookSignature([]byte(`{"event":"tampered"}`), sig, secret) {
		t.Fatal("webhook signature accepted for tampered body")
	}
}
