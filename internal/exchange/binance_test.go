package exchange

import "testing"

func TestParseFloatValid(t *testing.T) {
	v, err := parseFloat("12.34")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v != 12.34 {
		t.Fatalf("parseFloat = %v, want 12.34", v)
	}
}

func TestParseFloatInvalid(t *testing.T) {
	if _, err := parseFloat("not-a-number"); err == nil {
		t.Fatal("expected error for invalid input")
	}
}
