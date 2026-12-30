package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

func newModelsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "models",
		Short: "Manage local speech recognition and VAD models",
		Long: `Inspect, download, and verify local models for gleann-plugin-sound.

Supported model families:
  Whisper GGML (whisper.cpp): tiny, base, small, medium, large-v3-turbo (+ quantized q5/q8)
  Whisper ONNX (ONNX Runtime): onnx-tiny, onnx-base, onnx-small (+ .en variants)
  Nemotron ASR (streaming causal INT4): nemotron-3.5-asr-int4
  Neural VAD (Silero): silero-vad`,
	}

	cmd.AddCommand(
		newModelsListCmd(),
		newModelsDownloadCmd(),
		newModelsVerifyCmd(),
	)

	return cmd
}

func newModelsListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all available and downloaded models",
		Run: func(cmd *cobra.Command, args []string) {
			models := config.AllAvailableModels()
			fmt.Printf("%-24s  %-10s  %-12s  %s\n", "NAME", "SIZE", "STATUS", "FILE / BUNDLE")
			fmt.Println(strings.Repeat("─", 80))

			installedCount := 0
			for _, m := range models {
				status := "available"
				if config.IsModelDownloaded(m.FileName) {
					status = "✓ downloaded"
					installedCount++
				} else if m.Retired != "" {
					status = "retired"
				}
				fmt.Printf("%-24s  %-10s  %-12s  %s\n", m.Name, m.Size, status, m.FileName)
			}

			fmt.Println(strings.Repeat("─", 80))
			fmt.Printf("Total: %d models (%d installed in %s)\n", len(models), installedCount, config.ModelsDir())
		},
	}
}

func newModelsDownloadCmd() *cobra.Command {
	var (
		flagDefault bool
		flagVAD     bool
		flagAll     bool
	)

	cmd := &cobra.Command{
		Use:   "download [model-name...]",
		Short: "Download speech recognition or VAD models into ~/.gleann/models",
		Long: `Download speech recognition or VAD models into ~/.gleann/models.

Examples:
  gleann-plugin-sound models download --default             # Downloads base + silero-vad
  gleann-plugin-sound models download small silero-vad
  gleann-plugin-sound models download small-q5_1
  gleann-plugin-sound models download onnx-base
  gleann-plugin-sound models download nemotron-3.5-asr-int4`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var targets []config.WhisperModel

			if flagAll {
				for _, m := range config.AllAvailableModels() {
					if m.Retired == "" {
						targets = append(targets, m)
					}
				}
			} else if flagDefault || (len(args) == 0 && !flagVAD) {
				// Default profile: base (multilingual) + Silero VAD
				if m := config.FindModel(config.DefaultModelName); m != nil {
					targets = append(targets, *m)
				}
				targets = append(targets, config.SileroVADModel(), config.SileroVADGGUFModel())
			} else {
				if flagVAD {
					targets = append(targets, config.SileroVADModel(), config.SileroVADGGUFModel())
				}
				for _, name := range args {
					m := config.FindModel(name)
					if m == nil {
						return fmt.Errorf("unknown model %q (run 'gleann-plugin-sound models list' to see all available)", name)
					}
					targets = append(targets, *m)
				}
			}

			if len(targets) == 0 {
				fmt.Println("No models selected for download.")
				return nil
			}

			fmt.Printf("📦 Downloading %d model(s) into %s...\n\n", len(targets), config.ModelsDir())

			for _, m := range targets {
				fmt.Printf("==> Model: %s (%s)\n", m.DisplayName, m.Size)
				err := config.DownloadModelWithProgress(m, func(p config.DownloadProgress) {
					if p.Message != "" {
						fmt.Printf("\n  %s\n", p.Message)
					} else if p.TotalBytes > 0 {
						readMB := float64(p.BytesRead) / (1024 * 1024)
						totalMB := float64(p.TotalBytes) / (1024 * 1024)
						speedMB := p.SpeedBPS / (1024 * 1024)
						fmt.Printf("\r    [%d/%d] %s: %.1f%% (%.1f / %.1f MB) %.1f MB/s   ",
							p.FileIndex, p.TotalFiles, p.FileName, p.Percent, readMB, totalMB, speedMB)
					}
				})
				fmt.Println()
				if err != nil {
					return fmt.Errorf("failed downloading %s: %w", m.Name, err)
				}
				// List it in the config, so the Model settings offer it.
				if err := config.RegisterModel(m); err != nil {
					fmt.Printf("  (could not add %s to %s: %v)\n", m.Name, config.ConfigPath(), err)
				}
			}

			fmt.Println("\n✓ All requested models downloaded successfully.")
			return nil
		},
	}

	cmd.Flags().BoolVar(&flagDefault, "default", false, "Download default recommended models (base + silero-vad)")
	cmd.Flags().BoolVar(&flagVAD, "vad", false, "Download only Silero VAD model")
	cmd.Flags().BoolVar(&flagAll, "all", false, "Download all available models")

	return cmd
}

func newModelsVerifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "verify [model...]",
		Short: "Check installed models against their pinned sha256 (read-only)",
		Long: `Hash installed catalog files and compare them with the sha256 pinned in the
catalog. Per file the result is ok, mismatch (got and want), missing or
unpinned; "older" means the file is a version the catalog pinned before.

It never deletes, repairs or downloads anything. Without arguments every
catalog model that has at least one file on disk is checked; with model
names those models are checked and missing files are listed. The exit
status is 1 if any file mismatches.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var models []config.WhisperModel
			explicit := len(args) > 0
			if explicit {
				for _, name := range args {
					m := config.FindModel(name)
					if m == nil {
						return fmt.Errorf("unknown model %q (run 'gleann-plugin-sound models list' to see all available)", name)
					}
					models = append(models, *m)
				}
			} else {
				models = config.AllAvailableModels()
			}

			fmt.Printf("Verifying models in %s:\n\n", config.ModelsDir())
			counts := map[string]int{}
			notInstalled := 0
			for _, m := range models {
				checks := config.VerifyModel(m)
				present := false
				for _, c := range checks {
					if c.Status != config.VerifyMissing {
						present = true
					}
				}
				if !present && !explicit {
					notInstalled++
					continue
				}
				fmt.Printf("%s\n", m.Name)
				for _, c := range checks {
					counts[c.Status]++
					fmt.Printf("  %s\n", c)
				}
			}
			fmt.Printf("\n%d ok, %d mismatch, %d older, %d missing, %d unpinned", counts[config.VerifyOK],
				counts[config.VerifyMismatch], counts[config.VerifyOlder], counts[config.VerifyMissing], counts[config.VerifyUnpinned])
			if notInstalled > 0 {
				fmt.Printf("; %d catalog models not installed", notInstalled)
			}
			fmt.Println()
			if counts[config.VerifyMismatch] > 0 {
				return fmt.Errorf("%d file(s) do not match their pinned sha256", counts[config.VerifyMismatch])
			}
			return nil
		},
	}
}
