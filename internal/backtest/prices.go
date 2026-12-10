package backtest

import (
	"bufio"
	"io"
	"strconv"
	"strings"
)

// LoadPrices parses a price series from text: one price per line, or CSV with
// the price in the first column. Blank lines and lines starting with '#' are
// ignored. It returns an error on the first unparseable line.
func LoadPrices(r io.Reader) ([]float64, error) {
	var prices []float64
	sc := bufio.NewScanner(r)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		field := line
		if idx := strings.IndexByte(line, ','); idx >= 0 {
			field = strings.TrimSpace(line[:idx])
		}
		v, err := strconv.ParseFloat(field, 64)
		if err != nil {
			return nil, &parseError{line: lineNo, value: field, err: err}
		}
		prices = append(prices, v)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return prices, nil
}

type parseError struct {
	line  int
	value string
	err   error
}

func (e *parseError) Error() string {
	return "line " + strconv.Itoa(e.line) + ": invalid price " + strconv.Quote(e.value) + ": " + e.err.Error()
}
