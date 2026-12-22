// Package templates defines reusable strategy parameter presets.
package templates

import (
	"fmt"
	"strings"
	"time"
)

// Template is a named strategy preset that can be applied to a symbol/budget.
type Template struct {
	Name        string         `json:"name"`
	Strategy    string         `json:"strategy"`
	Symbol      string         `json:"symbol,omitempty"`
	Params      map[string]any `json:"params"`
	BudgetQuote float64        `json:"budgetQuote,omitempty"`
	BudgetBase  float64        `json:"budgetBase,omitempty"`
	CreatedAt   time.Time      `json:"createdAt,omitempty"`
}

// Validate checks a template definition.
func (t Template) Validate() error {
	if strings.TrimSpace(t.Name) == "" {
		return fmt.Errorf("template name is required")
	}
	if strings.TrimSpace(t.Strategy) == "" {
		return fmt.Errorf("template strategy is required")
	}
	return nil
}

// ValidateAll checks names uniqueness and fields.
func ValidateAll(list []Template) error {
	seen := map[string]bool{}
	for i, t := range list {
		if err := t.Validate(); err != nil {
			return fmt.Errorf("template[%d]: %w", i, err)
		}
		if seen[t.Name] {
			return fmt.Errorf("duplicate template name %q", t.Name)
		}
		seen[t.Name] = true
	}
	return nil
}
