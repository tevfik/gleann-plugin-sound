package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/datadir"
	"github.com/tevfik/gleann-plugin-sound/internal/fsutil"
	"github.com/tevfik/gleann-plugin-sound/internal/httpserver"
	"github.com/tevfik/gleann-plugin-sound/internal/systools"
)

// Supported audio/video extensions for document extraction.
var audioExtensions = httpserver.SupportedExts

// pluginEntry holds the fields this tool writes for its own entry. install
// edits plugins.json as raw JSON, so fields that are not listed here (token,
// ...) survive on every entry.
type pluginEntry struct {
	Name          string   `json:"name"`
	URL           string   `json:"url"`
	Command       []string `json:"command"`
	Capabilities  []string `json:"capabilities"`
	Extensions    []string `json:"extensions"`
	Timeout       int      `json:"timeout,omitempty"`
	Version       string   `json:"version,omitempty"`
	SchemaVersion int      `json:"schema_version,omitempty"`
	Priority      int      `json:"priority,omitempty"`
}

type pluginRegistry struct {
	Plugins []pluginEntry `json:"plugins"`
}

// newInstallPluginCmd creates the "install" subcommand.
//
// It registers gleann-plugin-sound as an audio-transcription plugin in ~/.gleann/plugins.json
// so that gleann's PluginManager can auto-start and route audio files to it.
//
// Usage:
//
//	gleann-plugin-sound install [--port 8767]
func newInstallPluginCmd() *cobra.Command {
	var port int
	var refresh bool

	cmd := &cobra.Command{
		Use:   "install",
		Short: "Register gleann-plugin-sound as a plugin in ~/.gleann/plugins.json",
		Long: `Registers gleann-plugin-sound in the gleann plugin registry so that
audio/video files are automatically transcribed during 'gleann build'.

This writes an entry to ~/.gleann/plugins.json with the current binary path and
the supported file extensions. If an existing entry for gleann-plugin-sound
exists, it is replaced.

A release build also fetches the gleann-asr-helper of its release when that is
missing or belongs to another release (see 'gleann-plugin-sound helper').

The server reads language, model and backend from ~/.gleann/sound.json when it
starts. Only settings given to this command (--language, --model, --backend,
--remote-url, --remote-model) are fixed in the entry.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var err error
			if refresh {
				err = refreshPlugin()
			} else {
				err = installPlugin(cmd, port)
			}
			if err == nil {
				// Local models run in the helper; a release build fetches the
				// one that belongs to it (also after 'update', which runs
				// 'install --refresh' with the new binary).
				ensureHelperQuietly(cmd.Context())
			}
			return err
		},
	}

	cmd.Flags().IntVar(&port, "port", 8767, "HTTP port for the plugin server")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "only update the version and file types of an existing entry (update does this)")
	addLanguageFlag(cmd)

	return cmd
}

func installPlugin(cmd *cobra.Command, port int) error {
	// Resolve the absolute path to this binary.
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}
	exePath, err = filepath.EvalSymlinks(exePath)
	if err != nil {
		return fmt.Errorf("resolve symlinks: %w", err)
	}

	// Build the auto-start command. It holds no setting from sound.json, which
	// plugin-serve reads when it starts.
	command := []string{exePath, "plugin-serve", "--port", fmt.Sprintf("%d", port)}
	command = append(command, explicitSettings(cmd)...)

	// A remote server needs no model file; its settings are checked at startup.
	if model, backend := serveEngine(cmd, config.Load()); !isRemoteBackend(backend) && model != "" {
		if _, _, err := localEngine(model, backend); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: %v\nDownload a model with 'gleann-plugin-sound models download' or choose one with 'gleann-plugin-sound tui'.\n", err)
		}
	}

	// Read existing registry.
	pluginsFile := filepath.Join(datadir.Dir(), "plugins.json")

	// The registry is edited as raw JSON: gleann owns fields this tool does not
	// know (token, ...), on every entry and at the top level, and a typed
	// round-trip would silently drop them.
	top := map[string]json.RawMessage{}
	var rawEntries []json.RawMessage
	data, err := os.ReadFile(pluginsFile)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("cannot read %s: %w: refusing to overwrite the registry", pluginsFile, err)
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &top); err != nil {
			return fmt.Errorf("%s is not valid JSON (%v); fix or remove it and run install again: refusing to overwrite the registry", pluginsFile, err)
		} else if raw, ok := top["plugins"]; ok {
			if err := json.Unmarshal(raw, &rawEntries); err != nil {
				return fmt.Errorf("the \"plugins\" list in %s is malformed (%v); fix it and run install again: refusing to overwrite the registry", pluginsFile, err)
			}
		}
	}

	// Remove old entry if present (update).
	// Also remove legacy "gleann-sound" entries and any plugin on the same port.
	// The previous sound entry's unknown fields (e.g. token) carry over.
	pluginURL := fmt.Sprintf("http://localhost:%d", port)
	kept := make([]json.RawMessage, 0, len(rawEntries)+1)
	prev := map[string]json.RawMessage{}
	for _, raw := range rawEntries {
		var id struct{ Name, URL string }
		_ = json.Unmarshal(raw, &id)
		if id.Name == "gleann-plugin-sound" || id.Name == "gleann-sound" || id.URL == pluginURL {
			if id.Name == "gleann-plugin-sound" {
				_ = json.Unmarshal(raw, &prev)
			}
			continue
		}
		kept = append(kept, raw)
	}

	// Add new entry: our fields over whatever the previous entry held.
	entry := pluginEntry{
		Name:          "gleann-plugin-sound",
		URL:           fmt.Sprintf("http://localhost:%d", port),
		Command:       command,
		Capabilities:  httpserver.Capabilities,
		Extensions:    audioExtensions,
		Version:       httpserver.PluginVersion,
		SchemaVersion: httpserver.SchemaVersion,
		Timeout:       1800,
	}
	entryJSON, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal plugin entry: %w", err)
	}
	var ours map[string]json.RawMessage
	_ = json.Unmarshal(entryJSON, &ours)
	for k, v := range ours {
		prev[k] = v
	}
	merged, err := json.Marshal(prev)
	if err != nil {
		return fmt.Errorf("marshal plugin entry: %w", err)
	}
	kept = append(kept, merged)
	pluginsJSON, err := json.Marshal(kept)
	if err != nil {
		return fmt.Errorf("marshal plugin list: %w", err)
	}
	top["plugins"] = pluginsJSON

	// Ensure ~/.gleann/ exists.
	if err := os.MkdirAll(filepath.Dir(pluginsFile), 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	// Write registry.
	data, err = json.MarshalIndent(top, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal registry: %w", err)
	}
	if err := writeFileAtomic(pluginsFile, data, 0o644); err != nil {
		return fmt.Errorf("write plugins file: %w", err)
	}

	fmt.Printf("Plugin 'gleann-plugin-sound' registered to %s\n", pluginsFile)
	fmt.Printf("  URL:          %s\n", entry.URL)
	fmt.Printf("  Command:      %v\n", entry.Command)
	fmt.Printf("  Extensions:   %v\n", entry.Extensions)
	fmt.Printf("  Settings:     read from %s when the server starts; flags in the command above beat them\n", config.ConfigPath())
	if t := systools.FFmpeg(); !t.OK {
		fmt.Fprintf(os.Stderr, "Warning: ffmpeg is not installed; %s needs it. Install it with: %s\n", t.NeededFor, t.Hint())
	}
	return nil
}

// refreshPlugin brings the registered entry up to date after this program was
// replaced: what depends on the version, and nothing the user may have changed.
// Without an entry it does nothing.
func refreshPlugin() error {
	path := filepath.Join(datadir.Dir(), "plugins.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) || err == nil && len(data) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	top := map[string]json.RawMessage{}
	var entries []json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	if raw, ok := top["plugins"]; ok {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return fmt.Errorf("the \"plugins\" list in %s is malformed: %w", path, err)
		}
	}
	for i, raw := range entries {
		entry := map[string]json.RawMessage{}
		var name string
		if json.Unmarshal(raw, &entry) != nil || json.Unmarshal(entry["name"], &name) != nil || name != "gleann-plugin-sound" {
			continue
		}
		for k, v := range map[string]any{
			"capabilities":   httpserver.Capabilities,
			"extensions":     audioExtensions,
			"version":        httpserver.PluginVersion,
			"schema_version": httpserver.SchemaVersion,
		} {
			if entry[k], err = json.Marshal(v); err != nil {
				return err
			}
		}
		if entries[i], err = json.Marshal(entry); err != nil {
			return err
		}
		if top["plugins"], err = json.Marshal(entries); err != nil {
			return err
		}
		out, err := json.MarshalIndent(top, "", "  ")
		if err != nil {
			return err
		}
		if err := writeFileAtomic(path, out, 0o600); err != nil {
			return err
		}
		fmt.Printf("Plugin entry updated to v%s\n", httpserver.PluginVersion)
		return nil
	}
	return nil
}

// soleInstalledModel picks the model when sound.json names none: the only
// listed model that exists on disk and fits backend (any backend when it is
// empty). It returns that model and its backend, or ("", backend) when there
// is no such model or more than one.
func soleInstalledModel(models []config.ModelEntry, backend string) (string, string) {
	var pick config.ModelEntry
	n := 0
	for _, e := range models {
		b := config.BackendForModel(e)
		if b == "" || (backend != "" && b != backend) {
			continue
		}
		if _, err := os.Stat(config.ExpandPath(e.Path)); err != nil {
			continue
		}
		pick, n = e, n+1
	}
	// The fallback model is the default anyway.
	if n != 1 || config.ExpandPath(pick.Path) == config.FallbackModelPath() {
		return "", backend
	}
	return config.ExpandPath(pick.Path), config.BackendForModel(pick)
}

// writeFileAtomic replaces path with data through a temp file and a rename,
// keeping the existing file's mode (perm is for a new file).
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm()
	}
	return fsutil.WriteFileAtomic(path, data, perm)
}
