package strategy

// Describer is an optional strategy capability: a short, plain-language
// description of what the strategy is doing right now.
type Describer interface {
	Describe() string
}

// OpenOrders extracts currently resting orders from a strategy state snapshot
// (supports Grid, GuardedGrid, DCA and Momentum state shapes).
func OpenOrders(state any) []OrderView {
	var out []OrderView
	switch v := state.(type) {
	case []OrderView:
		out = append(out, v...)
	case map[string]any:
		for _, key := range []string{"grid", "order", "orders"} {
			if sub, ok := v[key]; ok && sub != nil {
				out = append(out, OpenOrders(sub)...)
			}
		}
	case *OrderView:
		if v != nil {
			out = append(out, *v)
		}
	case OrderView:
		out = append(out, v)
	}
	return out
}
