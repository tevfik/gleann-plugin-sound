package main

import (
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/buildinfo"
	"github.com/tevfik/gleann-plugin-sound/internal/selfupdate"
)

// The desktop build keeps the archive names older installs and gleann's
// installer ask for; the server build has a name they never choose.
func TestReleaseArchiveNames(t *testing.T) {
	for _, tc := range []struct {
		flavor       string
		speakerNames bool
		want         string
	}{
		{"desktop", false, "gleann-plugin-sound-v2.0.0-"},
		{"desktop", true, "gleann-plugin-sound-onnx-v2.0.0-"},
		{"server", false, "gleann-sound-server-v2.0.0-"},
		{"server", true, "gleann-sound-server-v2.0.0-"},
	} {
		name, flavor := releaseArchive(tc.flavor, tc.speakerNames)
		if got := selfupdate.AssetName(name, flavor, "v2.0.0"); !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s, speaker names %v: %s, want %s…", tc.flavor, tc.speakerNames, got, tc.want)
		}
	}
	if strings.HasPrefix(serverArchive, updateRepo) {
		t.Errorf("%s starts with %s: older installs would take the server build for their own", serverArchive, updateRepo)
	}
}

func TestUpdateRejectsAnUnknownFlavor(t *testing.T) {
	err := runUpdate(t.Context(), true, false, "full")
	if err == nil || !strings.Contains(err.Error(), "server or desktop") {
		t.Errorf("got %v", err)
	}
}

// gleann reads "server build" in the answer to --version to tell which build
// is installed, and keeps a build that does not say so.
func TestBuildNameSaysWhichBuild(t *testing.T) {
	want := "server build"
	if buildinfo.Desktop {
		want = "desktop build"
	}
	if got := buildName(); !strings.HasPrefix(got, want) {
		t.Errorf("buildName() = %q, want it to start with %q", got, want)
	}
}
