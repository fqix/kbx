package mcpserver

import (
	"strings"
	"text/tabwriter"
)

// renderTable renders rows as space-aligned columns, like kubectl.
func renderTable(headers []string, rows [][]string) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', 0)
	w.Write([]byte(strings.Join(headers, "\t") + "\n"))
	for _, r := range rows {
		w.Write([]byte(strings.Join(r, "\t") + "\n"))
	}
	w.Flush()
	return b.String()
}
