package mcpserver

import (
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/prom"
)

// The last value of a series that has stopped is not a current one: say how
// old it is.
func TestRenderMetrics(t *testing.T) {
	points := [][2]float64{{100, 0.1}, {115, 0.3}}
	for name, c := range map[string]struct {
		series  prom.Series
		want    string // the fields of the row
		stopped bool
	}{
		"goes on": {prom.Series{Name: "cpu", Points: points}, "cpu 300m 100m 200m 300m", false},
		"stopped": {prom.Series{Name: "gpu_util", Points: points, Stopped: 22*60 + 5}, "gpu_util 30% (22m ago) 10% 20% 30%", true},
		"no data": {prom.Series{Name: "cpu"}, "cpu - - - -", false},
	} {
		t.Run(name, func(t *testing.T) {
			out := renderMetrics(prom.Result{Series: []prom.Series{c.series}})
			if got := strings.Join(strings.Fields(strings.Split(out, "\n")[1]), " "); got != c.want {
				t.Errorf("row %q, want %q", got, c.want)
			}
			if got := strings.Contains(out, "has stopped"); got != c.stopped {
				t.Errorf("note shown: %v, want %v\n%s", got, c.stopped, out)
			}
		})
	}
}
