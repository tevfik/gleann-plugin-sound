package main

import (
	"log"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// adoptSuccessors makes --model and --backend, whether they were given or come
// from sound.json, name what this version runs: settings written for an engine
// that no longer exists become the tc backend and the model's GGUF successor
// (config.Resolve). When the successor is not installed the values stay; the
// command that needs an engine then fails in localEngine with the way to get
// it, and every other command (models download among them) works.
func adoptSuccessors(cmd *cobra.Command) {
	model, backend := cmd.Flags().Lookup("model"), cmd.Flags().Lookup("backend")
	if model == nil || backend == nil {
		return
	}
	e, err := config.Resolve(model.Value.String(), backend.Value.String())
	if err != nil || e.Note == "" {
		return
	}
	log.Printf("[config] %s", e.Note)
	// Set on the values, not through Flags().Set: a default from sound.json
	// must not start to count as given on the command line.
	_ = model.Value.Set(e.Model)
	_ = backend.Value.Set(e.Backend)
}

// localEngine returns the model file and the backend to load for the settings
// of a local backend, or the reason why nothing can be loaded.
func localEngine(model, backend string) (path, name string, err error) {
	e, err := config.Resolve(model, backend)
	if err != nil {
		return "", "", err
	}
	if e.Note != "" {
		log.Printf("[config] %s", e.Note)
	}
	path, err = resolveModelPath(e.Model)
	if err != nil {
		return "", "", err
	}
	return path, e.Backend, nil
}
