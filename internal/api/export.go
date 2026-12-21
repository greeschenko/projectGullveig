package api

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
)

// writeRowsCSV converts arbitrary record slices (structs or maps) to CSV.
func writeRowsCSV(w http.ResponseWriter, raw any, filename string) {
	b, err := json.Marshal(raw)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var rows []map[string]any
	if err := json.Unmarshal(b, &rows); err != nil {
		// A single object or non-array result is wrapped as one row.
		var one map[string]any
		if err2 := json.Unmarshal(b, &one); err2 != nil {
			writeError(w, http.StatusInternalServerError, "cannot export data: "+err.Error())
			return
		}
		rows = []map[string]any{one}
	}
	keySet := map[string]bool{}
	for _, row := range rows {
		for k := range row {
			keySet[k] = true
		}
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	cw := csv.NewWriter(w)
	_ = cw.Write(keys)
	for _, row := range rows {
		rec := make([]string, len(keys))
		for i, k := range keys {
			v := row[k]
			switch val := v.(type) {
			case nil:
				rec[i] = ""
			case string:
				rec[i] = val
			case float64:
				rec[i] = strconv.FormatFloat(val, 'f', -1, 64)
			case bool:
				rec[i] = strconv.FormatBool(val)
			default:
				rec[i] = fmt.Sprintf("%v", val)
			}
		}
		_ = cw.Write(rec)
	}
	cw.Flush()
}

func (s *Server) handleExportTrades(w http.ResponseWriter, r *http.Request) {
	if s.trades == nil {
		writeError(w, http.StatusNotImplemented, "trades source not configured")
		return
	}
	data, err := s.trades(r.URL.Query().Get("bot"), 5000)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeRowsCSV(w, data, "gullveig-trades.csv")
}

func (s *Server) handleExportAudit(w http.ResponseWriter, _ *http.Request) {
	if s.audit == nil {
		writeError(w, http.StatusNotImplemented, "audit source not configured")
		return
	}
	data, err := s.audit(5000)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeRowsCSV(w, data, "gullveig-audit.csv")
}

func (s *Server) handleExportDecisions(w http.ResponseWriter, _ *http.Request) {
	if s.decisions == nil {
		writeError(w, http.StatusNotImplemented, "decisions source not configured")
		return
	}
	data, err := s.decisions(5000)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeRowsCSV(w, data, "gullveig-decisions.csv")
}

func (s *Server) handleExportEquity(w http.ResponseWriter, r *http.Request) {
	if s.equityTotals == nil {
		writeError(w, http.StatusNotImplemented, "equity source not configured")
		return
	}
	data, err := s.equityTotals(5000)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeRowsCSV(w, data, "gullveig-equity.csv")
}
