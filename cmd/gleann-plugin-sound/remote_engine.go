package main

import (
	"fmt"
	"log"

	"github.com/spf13/cobra"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// isRemoteBackend reports whether backend sends audio to a server; --model is
// then not a file and must not be resolved on disk.
func isRemoteBackend(backend string) bool { return backend == remote.BackendName }

// newEngine creates the transcriber for backend. The remote backend takes its
// settings from the --remote-* flags, the environment and sound.json (in that
// order); every other backend loads the model file.
func newEngine(cmd *cobra.Command, backend, modelPath string) (core.Transcriber, error) {
	if !isRemoteBackend(backend) {
		return core.NewTranscriber(backend, modelPath)
	}
	flagURL, _ := cmd.Flags().GetString("remote-url")
	flagModel, _ := cmd.Flags().GetString("remote-model")
	opts := remote.Resolve(config.Load(), flagURL, flagModel)
	e, err := remote.New(opts)
	if err != nil {
		return nil, err
	}
	if opts.Model != "" { // a discovered model is logged by remote.New
		log.Printf("[remote] OpenAI-compatible server %s, model %s", remote.Redact(opts.URL), e.Model())
	} else {
		log.Printf("[remote] OpenAI-compatible server %s", remote.Redact(opts.URL))
	}
	return e, nil
}

// engineDescription names what an engine loads, for log lines (never the key).
func engineDescription(cmd *cobra.Command, backend, modelPath string) string {
	if !isRemoteBackend(backend) {
		return fmt.Sprintf("model=%s", modelPath)
	}
	u, _ := cmd.Flags().GetString("remote-url")
	return "server=" + remote.Redact(remote.Resolve(config.Load(), u, "").URL)
}
