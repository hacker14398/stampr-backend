package fake

import (
	"context"
	"strings"
	"testing"
)

func TestScanCleanContent(t *testing.T) {
	res, err := New().Scan(context.Background(), strings.NewReader("a perfectly ordinary file"))
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if !res.Clean {
		t.Fatalf("clean content flagged infected: %+v", res)
	}
}

func TestScanEICARInfected(t *testing.T) {
	body := "%PDF-1.4\nX5O!P%@AP[4\\PZX54(P^)7CC)7}$EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*"
	res, err := New().Scan(context.Background(), strings.NewReader(body))
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if res.Clean {
		t.Fatal("EICAR content reported clean")
	}
	if res.Signature == "" {
		t.Fatal("infected result missing signature")
	}
}
