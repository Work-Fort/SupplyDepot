// SPDX-License-Identifier: Apache-2.0

// Command supply-depot runs the Supply Depot service, and asks a running one.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/SupplyDepot/internal/config"
)

// Version is set at link time.
var Version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := rootCommand().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "supply-depot:", err)
		stop()
		os.Exit(1) //nolint:gocritic // stop has run
	}
}

func rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           "supply-depot",
		Short:         "Quota, usage and account selection for WorkFort",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	daemon := &cobra.Command{
		Use:   "daemon",
		Short: "Serve the API",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(cmd.Flags())
			if err != nil {
				return err
			}
			return runDaemon(cmd.Context(), cfg)
		},
	}
	config.AddFlags(daemon.Flags())
	importHub := &cobra.Command{
		Use:   "import-hub FILE",
		Short: "Copy an allot-hub database into an empty Supply Depot one",
		Long: "Copy the usage, access keys, settings and policy of an allot-hub database into an empty\n" +
			"Supply Depot one. The hub's file is only read; use a backup (allot hub backup) of one in use.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			cfg, err := config.Load(cmd.Flags())
			if err != nil {
				return err
			}
			store, err := openStore(cmd.Context(), cfg.DB)
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, store.Close()) }()
			n, err := store.ImportHub(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Imported %d responses.\n", n)
			return err
		},
	}
	config.AddFlags(importHub.Flags())
	root.AddCommand(daemon, importHub)
	root.AddCommand(clientCommands()...)
	return root
}
