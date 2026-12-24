package plugin

import (
	"strings"
	"testing"
)

func TestPages(t *testing.T) {
	page := func(id, title, resource string) Manifest {
		return Manifest{Name: "x", Command: []string{"./x"}, Permissions: Permissions{Read: []string{"argoproj.io/applications", "pods"}},
			Contributes: Contributes{Pages: []PageContribution{{ID: id, Title: title, Resource: resource}}}}
	}
	twice := page("a", "A", "pods")
	twice.Contributes.Pages = append(twice.Contributes.Pages, twice.Contributes.Pages[0])
	for _, tc := range []struct {
		name string
		m    Manifest
		err  string
	}{
		{"group", page("a", "A", "argoproj.io/applications"), ""},
		{"core", page("a", "A", "pods"), ""},
		{"no id", page("", "A", "pods"), "unique id and a title"},
		{"no title", page("a", "", "pods"), "unique id and a title"},
		{"same id", twice, "unique id"},
		{"no resource", page("a", "A", ""), "needs the resource"},
		{"any resource", page("a", "A", "argoproj.io/*"), "needs the resource"},
		{"unreadable", page("a", "A", "secrets"), "does not ask to read"},
	} {
		if err := tc.m.validate(); (err == nil) != (tc.err == "") || err != nil && !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
	}
}
