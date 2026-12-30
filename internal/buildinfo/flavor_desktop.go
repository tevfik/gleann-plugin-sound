//go:build desktop

package buildinfo

// Flavor names the build; it selects the matching release asset. The desktop
// build is the server build plus the commands that use the machine it runs
// on: listen, dictate, daemon, devices, test, evaluate.
const Flavor = "desktop"

// Desktop reports whether the commands that use a microphone, hotkeys and the
// keyboard are built in.
const Desktop = true
