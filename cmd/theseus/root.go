package main

import (
	"log"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/fqix/theseus/internal/cli"
)

func init() {
	// or a double click on Theseus in Windows would only tell the user to run it in a terminal
	cobra.MousetrapHelpText = ""
}

// newRootCommand returns the command line for args, which calls run with the
// data directory. macOS and its debuggers start apps with arguments of their
// own, such as -psn_0_1234 or -NSDocumentRevisionsDebugMode YES. Those are
// ignored: to Cobra they are many flags of one letter, and one may be -h.
func newRootCommand(args []string, run func(dir string) error) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "theseus",
		Short:   "Desktop app for Kubernetes clusters",
		Args:    cobra.ArbitraryArgs,
		Version: version,
	}
	dataDir := cli.DataDirFlag(cmd)
	cmd.RunE = func(*cobra.Command, []string) error {
		cmd.SilenceUsage = true // errors from here on are not about how it is used
		dir, err := dataDir()
		if err != nil {
			return err
		}
		// for the Theseus that an update starts in place of this one, without arguments
		if err := os.Setenv("THESEUS_DATA_DIR", dir); err != nil {
			return err
		}
		return run(dir)
	}
	cmd.SetErrPrefix("theseus:")
	cmd.SetArgs(slices.DeleteFunc(slices.Clone(args), func(a string) bool {
		foreign := len(a) > 2 && a[0] == '-' && a[1] != '-'
		if foreign {
			log.Printf("ignored the argument %s", a)
		}
		return foreign
	}))
	return cmd
}
