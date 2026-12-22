package templates

import "testing"

func TestValidateAll(t *testing.T) {
	if err := ValidateAll([]Template{{Name: "a", Strategy: "grid"}, {Name: "b", Strategy: "dca"}}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateAll([]Template{{Name: "", Strategy: "grid"}}); err == nil {
		t.Fatal("expected name error")
	}
	if err := ValidateAll([]Template{{Name: "a", Strategy: "grid"}, {Name: "a", Strategy: "dca"}}); err == nil {
		t.Fatal("expected duplicate error")
	}
}
