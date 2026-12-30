//go:build !desktop

package buildinfo

// Flavor names the build; it selects the matching release asset. The server
// build transcribes files and streams for other programs (plugin-serve,
// transcribe) and uses nothing of the machine it runs on but its CPU: no
// sound device, no hotkeys, no keyboard, and without the onnx tag no C
// library.
const Flavor = "server"

// Desktop reports whether the commands that use a microphone, hotkeys and the
// keyboard (listen, dictate, daemon, devices, test, evaluate) are built in.
const Desktop = false
