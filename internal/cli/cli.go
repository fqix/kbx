// Package cli has what the command lines of Theseus and theseus-mcp share.
package cli

import (
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/fqix/theseus/internal/store"
)

// DataDirFlag adds --data-dir to a command. The returned function, for when
// the command runs, gives the directory: from the flag, or else from
// THESEUS_DATA_DIR, or else the default.
func DataDirFlag(cmd *cobra.Command) func() (string, error) {
	const name = "data-dir"
	cmd.Flags().String(name, "", `Theseus data directory (default "theseus" in the user's configuration directory) [$THESEUS_DATA_DIR]`)
	v := viper.New()
	v.SetEnvPrefix("THESEUS")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()
	return func() (string, error) {
		if err := v.BindPFlags(cmd.Flags()); err != nil {
			return "", err
		}
		if dir := v.GetString(name); dir != "" {
			return filepath.Abs(dir) // one directory has one name, by which the app finds its running instance
		}
		return store.DefaultDir()
	}
}
