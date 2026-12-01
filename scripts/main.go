package main

import (
	"os"

	"github.com/spf13/cobra"
)

func main() {
	command := &cobra.Command{
		Use:          "scripts",
		Short:        "Build panascais/ci-go images and update their configuration",
		SilenceUsage: true,
	}
	command.AddCommand(baseCommand(), buildCommand(), mirrorCommand(), planCommand(), publishCommand(), updateCommand())
	command.CompletionOptions.DisableDefaultCmd = true

	if command.Execute() != nil {
		os.Exit(1)
	}
}
