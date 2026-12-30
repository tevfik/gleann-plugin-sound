package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/buildinfo"
	"github.com/tevfik/gleann-plugin-sound/internal/httpserver"
	"github.com/tevfik/gleann-plugin-sound/internal/selfupdate"
)

const (
	updateOwner = "tevfik"
	updateRepo  = "gleann-plugin-sound"
)

func newUpdateCmd() *cobra.Command {
	var check, force bool
	cmd := &cobra.Command{
		Use:     "update",
		Aliases: []string{"upgrade"},
		Short:   "Update this binary from the latest GitHub release",
		Long: `Replaces this binary with the latest GitHub release of the same build
flavour (plain, or onnx: with speaker names), verified against the release's
checksums.txt; a release without a checksum for the archive is not installed. A flavour with no published build is never swapped for another one:
rebuild it instead (make build-onnx).

The gleann-asr-helper sidecar follows: the new binary fetches the helper of
its release when the installed one belongs to another release or is missing
(Linux); a helper built from the source tree is left alone. Models,
~/.gleann/sound.json and enrolled voices are not touched. Restart running
servers afterwards.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
			defer cancel()
			return runUpdate(ctx, check, force)
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "only report whether a newer release exists")
	cmd.Flags().BoolVar(&force, "force", false, "reinstall even when already up to date")
	return cmd
}

func runUpdate(ctx context.Context, check, force bool) error {
	rel, err := selfupdate.Latest(ctx, updateOwner, updateRepo)
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	current := httpserver.PluginVersion
	newer, ok := selfupdate.IsNewer(current, rel.Tag)
	if ok && !newer && !force {
		fmt.Printf("%s %s (%s build) is up to date (latest %s)\n", updateRepo, current, buildinfo.Flavor, rel.Tag)
		return nil
	}
	if check {
		fmt.Printf("update available: %s -> %s (%s build)\n", current, rel.Tag, buildinfo.Flavor)
		return nil
	}
	dest, err := os.Executable()
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(dest); err == nil {
		dest = resolved
	}
	if err := selfupdate.Install(ctx, rel, updateRepo, buildinfo.Flavor, dest); err != nil {
		return fmt.Errorf("update: %w", err)
	}
	refreshEntry(ctx, dest)
	fmt.Printf("updated %s to %s. Restart running servers (plugin-serve, dictate daemon) to use it.\n", dest, rel.Tag)
	return nil
}

// refreshEntry has the new program update its entry in plugins.json: gleann
// sends only the file types listed there, and the new version may read more.
func refreshEntry(ctx context.Context, program string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "install", "--refresh")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "update: the entry in plugins.json was not updated (%v); run: %s install\n", err, program)
	}
}
