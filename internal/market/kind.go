package market

import "strings"

// MainIndices is the board strip, in display order.
var MainIndices = []string{"EGX30", "EGX33", "EGX70", "EGX100"}

var knownIndexes = map[string]struct{}{
	"EGX30": {}, "EGX33": {}, "EGX30CWI": {}, "EGX70": {}, "EGX100": {},
}

func Classify(symbol string, meta map[string]string, extra []string) string {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if _, ok := knownIndexes[symbol]; ok {
		return "index"
	}
	for _, raw := range extra {
		if strings.EqualFold(strings.TrimSpace(raw), symbol) {
			return "index"
		}
	}
	for key, value := range meta {
		name := strings.ToUpper(key)
		val := strings.ToUpper(strings.TrimSpace(value))
		if strings.Contains(name, "TYPE") && strings.Contains(val, "INDEX") {
			return "index"
		}
		if strings.Contains(name, "INDEX") && (val == "1" || val == "Y" || val == "TRUE") {
			return "index"
		}
	}
	return "equity"
}
