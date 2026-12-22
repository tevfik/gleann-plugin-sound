package systools

// FFmpeg reports ffmpeg and ffprobe, which decode every file that is
// transcribed. Live audio (dictate, listen, /live) does not need them.
func FFmpeg() Tool {
	return Check([]Spec{{
		Name:      "ffmpeg",
		Programs:  []string{"ffmpeg", "ffprobe"},
		NeededFor: "transcribing audio and video files",
		Packages: map[string]string{"apt-get": "ffmpeg", "dnf": "ffmpeg-free", "pacman": "ffmpeg",
			"zypper": "ffmpeg", "apk": "ffmpeg", "brew": "ffmpeg"},
	}})[0]
}
