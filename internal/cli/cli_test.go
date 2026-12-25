package cli

import (
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"github.com/fqix/theseus/internal/store"
)

func TestDataDirFlag(t *testing.T) {
	standard, err := store.DefaultDir()
	if err != nil {
		t.Fatal(err)
	}
	abs := func(dir string) string {
		dir, err := filepath.Abs(dir)
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	for _, x := range []struct {
		args []string
		env  string
		want string
	}{
		{nil, "", standard},
		{nil, "/from/env", abs("/from/env")},
		{[]string{"--data-dir", "/from/flag"}, "/from/env", abs("/from/flag")},
		{[]string{"--data-dir=relative"}, "", abs("relative")},
	} {
		t.Setenv("THESEUS_DATA_DIR", x.env)
		cmd := &cobra.Command{Use: "x"}
		dataDir := DataDirFlag(cmd)
		var got string
		cmd.RunE = func(*cobra.Command, []string) (err error) { got, err = dataDir(); return err }
		cmd.SetArgs(append([]string{}, x.args...))
		if err := cmd.Execute(); err != nil || got != x.want {
			t.Errorf("%v with %q: %q %v, want %q", x.args, x.env, got, err, x.want)
		}
	}
}
