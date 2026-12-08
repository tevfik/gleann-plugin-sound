package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// resolveRefineModelFor is resolveRefineModel for a command that runs backend:
// with the openai backend (chosen by --backend or by "backend" in sound.json)
// the "refine_model" setting is not used, so --backend openai needs no
// --refine-model=off. An explicit --refine-model flag still wins.
func resolveRefineModelFor(backend, flag string) string {
	if isRemoteBackend(backend) && strings.TrimSpace(flag) == "" {
		return ""
	}
	return resolveRefineModel(flag)
}

// resolveRefineModel returns the GGUF refiner model to use: the flag if given,
// otherwise "refine_model" from sound.json. "off" (or "none") disables refinement
// even when the config sets a model.
func resolveRefineModel(flag string) string {
	switch strings.ToLower(strings.TrimSpace(flag)) {
	case "off", "none", "no":
		return ""
	case "":
		if cfg := config.Load(); cfg != nil {
			return cfg.RefineModel
		}
		return ""
	}
	return flag
}

// resolveRefineIdleExit returns how long the refiner's helper may stay unused
// before it is stopped: --refine-idle-exit if given, otherwise
// "refine_idle_exit" from sound.json; 0 (the default) keeps it loaded.
func resolveRefineIdleExit(cmd *cobra.Command) (time.Duration, error) {
	v, source := "", "--refine-idle-exit"
	if f := cmd.Flags().Lookup("refine-idle-exit"); f != nil && f.Changed {
		v = f.Value.String()
	} else if cfg := config.Load(); cfg != nil {
		v, source = cfg.RefineIdleExit, "refine_idle_exit in sound.json"
	}
	d, err := config.ParseIdleExit(v)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", source, v, err)
	}
	return d, nil
}

// backendName returns the --backend value of cmd (its default is the backend
// from sound.json).
func backendName(cmd *cobra.Command) string {
	b, _ := cmd.Flags().GetString("backend")
	return b
}
