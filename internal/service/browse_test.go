package service

import (
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/fqix/theseus/internal/kube"
)

func TestTableViewExtraColumns(t *testing.T) {
	row := func(meta string, cells ...any) metav1.TableRow {
		return metav1.TableRow{Cells: cells, Object: runtime.RawExtension{Raw: []byte(`{"metadata":` + meta + `}`)}}
	}
	tbl := &metav1.Table{
		// a wide column need not be the last one
		ColumnDefinitions: []metav1.TableColumnDefinition{{Name: "Name"}, {Name: "IP", Priority: 1}, {Name: "Age"}, {Name: "Node", Priority: 1}},
		Rows: []metav1.TableRow{
			row(`{"namespace":"web","name":"a","labels":{"app":"x"}}`, "a", "10.0.0.1", "5d", "n1"),
			row(`{"namespace":"web","name":"b"}`, "b", nil, "2h", "n2"),
		},
	}
	r := kube.Resource{GVK: schema.GroupVersionKind{Version: "v1", Kind: "Pod"}, Namespaced: true}
	for name, tc := range map[string]struct {
		extra ExtraColumns
		cols  string
		wide  []int
		cells [2]string
	}{
		"default":         {ExtraColumns{}, "Name|Age", nil, [2]string{"a|5d", "b|2h"}},
		"wide":            {ExtraColumns{Wide: true}, "Name|IP|Age|Node", []int{1, 3}, [2]string{"a|10.0.0.1|5d|n1", "b|<none>|2h|n2"}},
		"labels":          {ExtraColumns{Labels: []string{"app", "tier"}}, "Name|Age|app|tier", nil, [2]string{"a|5d|x|", "b|2h||"}},
		"wide and labels": {ExtraColumns{Wide: true, Labels: []string{"app"}}, "Name|IP|Age|Node|app", []int{1, 3}, [2]string{"a|10.0.0.1|5d|n1|x", "b|<none>|2h|n2|"}},
	} {
		v := tableView(tbl, r, nil, tc.extra)
		if strings.Join(v.Columns, "|") != tc.cols || !slices.Equal(v.Wide, tc.wide) {
			t.Errorf("%s: columns %q, wide %v", name, v.Columns, v.Wide)
		}
		for i, want := range tc.cells {
			if got := strings.Join(v.Rows[i].Cells, "|"); got != want {
				t.Errorf("%s: row %d is %q, want %q", name, i, got, want)
			}
		}
	}
}

// A label goes into a kubectl argument, where a comma would start another one.
func TestListRefusesBadLabels(t *testing.T) {
	for _, l := range []string{"", "a,b", "a b", "-a", "a/b/c"} {
		if _, err := (&BrowseService{}).List(t.Context(), "c", "pods", "", "", ExtraColumns{Labels: []string{l}}); err == nil || !strings.Contains(err.Error(), "label") {
			t.Errorf("%q: %v", l, err)
		}
	}
}

// The frontend connects again by itself only when told that the cluster could not be reached.
func TestMarkUnreachable(t *testing.T) {
	err := markUnreachable(&net.OpError{Op: "dial", Err: errors.New("refused")})
	if b, _ := json.Marshal(&err); string(b) != `{"unreachable":true}` || err.Error() != "dial: refused" {
		t.Errorf("%s: %v", b, err)
	}
	denied := errors.New("Unauthorized")
	if markUnreachable(denied) != denied || markUnreachable(nil) != nil {
		t.Error("other errors must stay as they are")
	}
}
