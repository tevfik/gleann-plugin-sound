package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"time"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/httpserver"
	"github.com/tevfik/gleann-plugin-sound/internal/selfupdate"
	"github.com/tevfik/gleann-plugin-sound/internal/tcasr"
)

// releaseVersion matches the version of a published build (1.2.3). A build
// from the source tree says "dev" or carries a pseudo-version.
var releaseVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func newHelperCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "helper",
		Short: "Show or install gleann-asr-helper, the program that runs local models",
		Long: `Local models (the tc backend, the refiner, the Silero VAD GGUF) run in a
separate program, gleann-asr-helper. Without a subcommand this shows which one
is used.

It is looked for in $GLEANN_ASR_HELPER, next to this binary, in ~/.gleann/bin,
in ~/.local/bin and on $PATH. 'install', 'update' and 'models download
--default' fetch it when it is missing or belongs to another release; a helper
built from the source tree (make asr-helper) is never replaced.

Releases carry the helper for Linux (x86_64, arm64). Elsewhere build it from
the source tree, or use a server (--backend openai).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := tcasr.FindHelper()
			if err != nil {
				return err
			}
			switch v := tcasr.HelperVersion(cmd.Context(), path); {
			case v == "":
				fmt.Printf("%s (says no version: built before 'helper install' existed)\n", path)
			case releaseVersion.MatchString(v):
				fmt.Printf("%s (release %s)\n", path, v)
			default:
				fmt.Printf("%s (built from source: %s)\n", path, v)
			}
			return nil
		},
	}

	var force bool
	install := &cobra.Command{
		Use:   "install",
		Short: "Download the gleann-asr-helper of this release",
		Long: `Downloads the gleann-asr-helper that belongs to this version of
gleann-plugin-sound from its GitHub release, verified against the release's
checksums.txt, into ~/.gleann/bin; a helper of another release that is already
installed is replaced where it is. Nothing happens when the right one is there.

A helper built from the source tree is left alone unless --force is given.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
			defer cancel()
			return ensureHelper(ctx, os.Stdout, true, force)
		},
	}
	install.Flags().BoolVar(&force, "force", false, "download again, also over a helper built from source")
	cmd.AddCommand(install)
	return cmd
}

// ensureHelperQuietly is ensureHelper for the commands that set the plugin up
// (install, models download --default): the helper is one of the things they
// prepare, and failing to get it is a note, not their failure.
func ensureHelperQuietly(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	_ = ensureHelper(ctx, os.Stderr, false, false)
}

// ensureHelper makes sure a gleann-asr-helper that matches this version is
// installed. asked is true for 'helper install': everything is reported and
// what cannot be done is an error. Otherwise only what changed or needs the
// user is printed, and nothing is fetched for a build from the source tree,
// whose helper comes from the same tree.
func ensureHelper(ctx context.Context, out io.Writer, asked, force bool) error {
	if p := os.Getenv(tcasr.HelperEnv); p != "" {
		if asked {
			return fmt.Errorf("%s points to %s: unset it to have the helper installed", tcasr.HelperEnv, p)
		}
		return nil
	}
	version := httpserver.PluginVersion
	released := releaseVersion.MatchString(version)
	if !released && !asked {
		return nil
	}
	found, findErr := tcasr.FindHelper()
	if findErr == nil && !force {
		have := tcasr.HelperVersion(ctx, found)
		switch {
		case released && have == version:
			if asked {
				fmt.Fprintf(out, "%s %s at %s is up to date\n", tcasr.HelperName, have, found)
			}
			return nil
		case have != "" && !releaseVersion.MatchString(have):
			if asked {
				fmt.Fprintf(out, "%s at %s was built from source (%s) and is left as it is; rebuild it with 'make asr-helper', or replace it with --force\n", tcasr.HelperName, found, have)
			}
			return nil
		}
	}

	fail := func(err error) error {
		if asked {
			return err
		}
		fmt.Fprintf(out, "%s was not installed (%v); local models need it: run 'gleann-plugin-sound helper install'\n", tcasr.HelperName, err)
		return err
	}
	var rel *selfupdate.Release
	var err error
	if released {
		rel, err = selfupdate.ByTag(ctx, updateOwner, updateRepo, "v"+version)
	} else {
		if rel, err = selfupdate.Latest(ctx, updateOwner, updateRepo); err == nil {
			fmt.Fprintf(out, "this is a build from source (%s): taking the helper of the latest release %s, which may not match it; 'make asr-helper' builds the matching one\n", version, rel.Tag)
		}
	}
	if err != nil {
		return fail(err)
	}
	if !selfupdate.HasAsset(rel, tcasr.HelperName, "") {
		err := fmt.Errorf("release %s has no %s for %s/%s: build it from the source tree (make asr-helper) or use a server (--backend openai)",
			rel.Tag, tcasr.HelperName, runtime.GOOS, runtime.GOARCH)
		if asked {
			return err
		}
		return nil // nothing to fetch on this platform: not worth a line at every install
	}
	dest := tcasr.ManagedHelperPath()
	if findErr == nil {
		dest = found
		if resolved, err := filepath.EvalSymlinks(dest); err == nil {
			dest = resolved
		}
	}
	if err := selfupdate.Install(ctx, rel, tcasr.HelperName, "", dest); err != nil {
		return fail(fmt.Errorf("%s: %w", dest, err))
	}
	fmt.Fprintf(out, "installed %s %s at %s\n", tcasr.HelperName, rel.Tag, dest)
	return nil
}
