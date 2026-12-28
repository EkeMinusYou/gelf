package cmd

import (
	"fmt"
	"os"

	"github.com/EkeMinusYou/gelf/internal/config"
	"github.com/spf13/cobra"
)

func newConfigCommand(deps dependencies) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Manage gelf configuration"}
	cmd.AddCommand(&cobra.Command{Use: "list", Short: "List current configuration", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := deps.LoadConfig()
			if err != nil {
				return fmt.Errorf("failed to load configuration: %w", err)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Current Configuration:\n======================\nProvider:          %s\n", cfg.Provider)
			if cfg.Provider == config.ProviderAgy {
				fmt.Fprintf(out, "Agy Command:       %s\n", cfg.AgyCommand)
			}
			fmt.Fprintf(out, "Project ID:        %s\nLocation:          %s\nFlash Model:       %s\nPro Model:         %s\nCommit Model:      %s\nCommit Language:   %s\nCommit Diff Limit: %d bytes\nPR Model:          %s\nPR Language:       %s\nPR Title Language: %s\nPR Body Language:  %s\nPR Diff Limit:     %d bytes\nColor:             %s\n", cfg.ProjectID, cfg.Location, cfg.FlashModel.Name, cfg.ProModel.Name, cfg.CommitModel.Name, cfg.CommitLanguage, cfg.CommitMaxDiffBytes, cfg.PRModel.Name, cfg.PRLanguage, cfg.PRTitleLanguage, cfg.PRBodyLanguage, cfg.PRMaxDiffBytes, cfg.Color)
			fmt.Fprintf(out, "PR Session Logs:   %t\nPR Session Count:  %d\nPR Session Limit:  %d bytes\n", cfg.PRSessionLogs, cfg.PRSessionLogCount, cfg.PRMaxSessionLogBytes)
			fmt.Fprintf(out, "Commit Thinking:   %s\nCommit Timeout:    %s\n", cfg.CommitThinking, cfg.CommitTimeout)
			fmt.Fprintf(out, "Commit Cache:      %t\n", cfg.CommitCache)
			fmt.Fprintf(out, "API Version:       %s\n", cfg.APIVersion)
			fmt.Fprintf(out, "Flash Location:    %s\nPro Location:      %s\nCommit Location:   %s\nPR Location:       %s\n", cfg.FlashModel.Location, cfg.ProModel.Location, cfg.CommitModel.Location, cfg.PRModel.Location)
			fmt.Fprintln(out, "\nEnvironment Variables:\n======================")
			for _, name := range []string{"GELF_PROVIDER", "GELF_AGY_COMMAND", "VERTEXAI_PROJECT", "GOOGLE_CLOUD_PROJECT", "VERTEXAI_LOCATION", "GELF_CREDENTIALS", "GOOGLE_APPLICATION_CREDENTIALS"} {
				value := os.Getenv(name)
				if value == "" {
					value = "(not set)"
				}
				fmt.Fprintf(out, "%-30s %s\n", name+":", value)
			}
			return nil
		},
	})
	return cmd
}
