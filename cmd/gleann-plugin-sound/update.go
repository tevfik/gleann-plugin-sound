package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	var flavor string
	cmd := &cobra.Command{
		Use:     "update",
		Aliases: []string{"upgrade"},
		Short:   "Update this binary from the latest GitHub release",
		Long: `Replaces this binary with the latest GitHub release of the same build
(server, or desktop: with listen, dictate and the other commands that use a
microphone, hotkeys and the keyboard), verified against the release's
checksums.txt; a release without a checksum for the archive is not installed.

--flavor switches builds: 'update --flavor desktop' turns a server build into
the desktop build, 'update --flavor server' the other way. The desktop build
needs a desktop to run: on Linux the X11 libraries (libx11-6, libxtst6) and a
sound system. A build that names speakers (ONNX Runtime) keeps doing so; the
Linux server build of a release always does.

The gleann-asr-helper sidecar follows: the new binary fetches the helper of
its release when the installed one belongs to another release or is missing
(Linux); a helper built from the source tree is left alone. Models,
~/.gleann/sound.json and enrolled voices are not touched. Restart running
servers afterwards.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
			defer cancel()
			return runUpdate(ctx, check, force, flavor)
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "only report whether a newer release exists")
	cmd.Flags().BoolVar(&force, "force", false, "reinstall even when already up to date")
	cmd.Flags().StringVar(&flavor, "flavor", buildinfo.Flavor, "build to install: server or desktop (default: the build that is running)")
	return cmd
}

func runUpdate(ctx context.Context, check, force bool, flavor string) error {
	if flavor != "server" && flavor != "desktop" {
		return fmt.Errorf("update: unknown --flavor %q (server or desktop)", flavor)
	}
	// Releases name speakers on Linux only; elsewhere a build that does was
	// made from source, and the release would silently take that away.
	if buildinfo.SpeakerNames && runtime.GOOS != "linux" {
		return fmt.Errorf("update: this build names speakers (ONNX Runtime) and the release for %s does not: rebuild it from the source tree instead", runtime.GOOS)
	}
	rel, err := selfupdate.Latest(ctx, updateOwner, updateRepo)
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	current := httpserver.PluginVersion
	switching := flavor != buildinfo.Flavor
	newer, ok := selfupdate.IsNewer(current, rel.Tag)
	if ok && !newer && !force && !switching {
		fmt.Printf("%s %s (%s build) is up to date (latest %s)\n", updateRepo, current, buildinfo.Flavor, rel.Tag)
		return nil
	}
	if check {
		if switching {
			fmt.Printf("would install %s (%s build) over %s (%s build)\n", rel.Tag, flavor, current, buildinfo.Flavor)
		} else {
			fmt.Printf("update available: %s -> %s (%s build)\n", current, rel.Tag, buildinfo.Flavor)
		}
		return nil
	}
	dest, err := os.Executable()
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(dest); err == nil {
		dest = resolved
	}
	name, archiveFlavor := releaseArchive(flavor, buildinfo.SpeakerNames)
	if err := selfupdate.Install(ctx, rel, name, archiveFlavor, dest); err != nil {
		return fmt.Errorf("update: %w", err)
	}
	refreshEntry(ctx, dest)
	fmt.Printf("updated %s to %s (%s build). Restart running servers (plugin-serve, dictate daemon) to use it.\n", dest, rel.Tag, flavor)
	return nil
}

// serverArchive is the name the archives of the server build start with. It
// is not the repository's name on purpose: 'update' of 1.5 and earlier and
// gleann's installer choose among the archives that start with
// gleann-plugin-sound, and they must keep finding a build with dictation there.
const serverArchive = "gleann-sound-server"

// releaseArchive names the archive of a build in a release: the name it
// starts with and its flavour. The desktop build keeps the names it had before
// there was a server build: "onnx" with speaker names, no flavour without.
func releaseArchive(flavor string, speakerNames bool) (name, archiveFlavor string) {
	switch {
	case flavor == "server":
		return serverArchive, ""
	case speakerNames:
		return updateRepo, "onnx"
	}
	return updateRepo, ""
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
