package prom

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
)

// api asks an endpoint of Prometheus' HTTP API through the service proxy and
// decodes the data of its answer. The reason for a refusal, such as a mistake
// in a query, is in the answer; client-go only tells the status.
func api(ctx context.Context, kc kubernetes.Interface, t Target, endpoint string, params url.Values, data any) error {
	req := kc.CoreV1().RESTClient().Get().AbsPath(t.path(endpoint))
	for k, vs := range params {
		for _, v := range vs {
			req = req.Param(k, v)
		}
	}
	raw, err := req.Do(ctx).Raw()
	var answer struct {
		Status string          `json:"status"`
		Error  string          `json:"error"`
		Data   json.RawMessage `json:"data"`
	}
	jerr := json.Unmarshal(raw, &answer)
	if jerr == nil && answer.Error != "" {
		return fmt.Errorf("prometheus: %s", answer.Error)
	}
	if apierrors.IsBadRequest(err) { // kubectl on an SSH host drops the answer
		return errors.New("prometheus refused the request, most likely for a mistake in the query; this connection does not pass on its reason")
	}
	if err != nil {
		return err
	}
	if jerr != nil || answer.Status != "success" {
		return fmt.Errorf("not a Prometheus answer: %.200s", raw)
	}
	return json.Unmarshal(answer.Data, data)
}

// Point is one value at a time. The value can be NaN or infinite.
type Point struct {
	Time  time.Time
	Value float64
}

// LabeledSeries is one series of the result of a query.
type LabeledSeries struct {
	Labels map[string]string
	Points []Point // one for an instant query
	// Stopped is the age of the last point of a range when it is not a current
	// one, as in Series.
	Stopped time.Duration
}

// Eval runs any PromQL query: at now, or over the time before now when over is
// set. The series keep the order Prometheus gives them, so topk and sort work.
func Eval(ctx context.Context, kc kubernetes.Interface, t Target, query string, now time.Time, over, step time.Duration) ([]LabeledSeries, error) {
	params := url.Values{"query": {query}}
	endpoint := "query"
	if over > 0 {
		endpoint = "query_range"
		params.Set("start", strconv.FormatInt(now.Add(-over).Unix(), 10))
		params.Set("end", strconv.FormatInt(now.Unix(), 10))
		params.Set("step", strconv.Itoa(int(step.Seconds())))
	} else {
		params.Set("time", strconv.FormatInt(now.Unix(), 10))
	}
	var data struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	}
	if err := api(ctx, kc, t, endpoint, params, &data); err != nil {
		return nil, err
	}
	if data.ResultType == "scalar" || data.ResultType == "string" {
		var v [2]any
		if err := json.Unmarshal(data.Result, &v); err != nil {
			return nil, err
		}
		p, err := point(v)
		if err != nil {
			return nil, err
		}
		return []LabeledSeries{{Points: []Point{p}}}, nil
	}
	var result []struct {
		Metric map[string]string `json:"metric"`
		Value  *[2]any           `json:"value"`
		Values [][2]any          `json:"values"`
	}
	if err := json.Unmarshal(data.Result, &result); err != nil {
		return nil, err
	}
	out := make([]LabeledSeries, 0, len(result))
	for _, r := range result {
		if r.Value != nil {
			r.Values = [][2]any{*r.Value}
		}
		s := LabeledSeries{Labels: r.Metric}
		for _, v := range r.Values {
			p, err := point(v)
			if err != nil {
				return nil, err
			}
			s.Points = append(s.Points, p)
		}
		if len(s.Points) == 0 {
			continue // native histograms, which have no single value
		}
		if over > 0 {
			last := [][2]float64{{float64(s.Points[len(s.Points)-1].Time.Unix()), 0}}
			s.Stopped = time.Duration(stopped(last, now, int(step.Seconds()))) * time.Second
		}
		out = append(out, s)
	}
	return out, nil
}

func point(v [2]any) (Point, error) {
	ts, _ := v[0].(float64)
	str, _ := v[1].(string)
	f, err := strconv.ParseFloat(str, 64)
	if err != nil {
		return Point{}, fmt.Errorf("the query gives %q, which is not a number", str)
	}
	return Point{Time: time.UnixMilli(int64(ts * 1000)), Value: f}, nil
}

// Metric is a metric Prometheus has series of.
type Metric struct {
	Name, Type, Help string
}

// Metrics returns the metrics whose name contains all words of keyword, in any
// order and case. Those recorded by rules have no type and help; noHelp is why
// none of them has.
func Metrics(ctx context.Context, kc kubernetes.Interface, t Target, keyword string) (out []Metric, noHelp, err error) {
	var names []string
	if err := api(ctx, kc, t, "label/__name__/values", nil, &names); err != nil {
		return nil, nil, err
	}
	words := strings.Fields(strings.ToLower(keyword))
	for _, n := range names {
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(strings.ToLower(n), w) }) {
			out = append(out, Metric{Name: n})
		}
	}
	if len(out) == 0 {
		return out, nil, nil
	}
	var meta map[string][]struct{ Type, Help string }
	if err := api(ctx, kc, t, "metadata", url.Values{"limit_per_metric": {"1"}}, &meta); err != nil {
		return out, err, nil // the names alone are useful
	}
	for i, m := range out {
		name := m.Name
		if _, ok := meta[name]; !ok { // the series of a histogram or summary
			for _, suffix := range []string{"_bucket", "_sum", "_count"} {
				name = strings.TrimSuffix(name, suffix)
			}
		}
		if md := meta[name]; len(md) > 0 {
			out[i].Type, out[i].Help = md[0].Type, md[0].Help
		}
	}
	return out, nil, nil
}

// Label is a label of the series of a selector with the values it has.
type Label struct {
	Name   string
	Values []string // sorted
}

// Labels returns the labels of the series that match a selector, such as a
// metric name or up{job="x"}, within the time before now, and how many series
// there are.
func Labels(ctx context.Context, kc kubernetes.Interface, t Target, selector string, now time.Time, over time.Duration) ([]Label, int, error) {
	var series []map[string]string
	err := api(ctx, kc, t, "series", url.Values{
		"match[]": {selector},
		"start":   {strconv.FormatInt(now.Add(-over).Unix(), 10)},
		"end":     {strconv.FormatInt(now.Unix(), 10)},
	}, &series)
	if err != nil {
		return nil, 0, err
	}
	values := map[string]map[string]bool{}
	for _, s := range series {
		for k, v := range s {
			if values[k] == nil {
				values[k] = map[string]bool{}
			}
			values[k][v] = true
		}
	}
	var out []Label
	for k, vs := range values {
		l := Label{Name: k}
		for v := range vs {
			l.Values = append(l.Values, v)
		}
		slices.Sort(l.Values)
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b Label) int { return strings.Compare(a.Name, b.Name) })
	return out, len(series), nil
}

// Alert is an alert of Prometheus' own rules.
type Alert struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	State       string            `json:"state"` // firing or pending
	ActiveAt    time.Time         `json:"activeAt"`
}

// Summary is what the alert says of itself, in the annotation it uses for that.
func (a Alert) Summary() string {
	for _, k := range []string{"summary", "message", "description"} {
		if v := a.Annotations[k]; v != "" {
			return v
		}
	}
	return ""
}

// SortAlerts puts the most severe alerts first, and of those the newest.
func SortAlerts(alerts []Alert) {
	rank := func(a Alert) int {
		if i := slices.Index([]string{"critical", "error", "warning", "info", "none"}, strings.ToLower(a.Labels["severity"])); i >= 0 {
			return i
		}
		return 2 // unknown: between error and info
	}
	slices.SortStableFunc(alerts, func(a, b Alert) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return b.ActiveAt.Compare(a.ActiveAt)
	})
}

// Alerts returns the pending and firing alerts, and how many alert rules
// Prometheus has: without any, no alerts does not mean that all is well.
func Alerts(ctx context.Context, kc kubernetes.Interface, t Target) ([]Alert, int, error) {
	var alerts struct {
		Alerts []Alert `json:"alerts"`
	}
	if err := api(ctx, kc, t, "alerts", nil, &alerts); err != nil {
		return nil, 0, err
	}
	var rules struct {
		Groups []struct {
			Rules []json.RawMessage `json:"rules"`
		} `json:"groups"`
	}
	if err := api(ctx, kc, t, "rules", url.Values{"type": {"alert"}}, &rules); err != nil {
		return nil, 0, err
	}
	n := 0
	for _, g := range rules.Groups {
		n += len(g.Rules)
	}
	return alerts.Alerts, n, nil
}
