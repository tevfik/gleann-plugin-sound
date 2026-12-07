//go:build !linux

package tcasr

import "os/exec"

// dieWithParent is Linux-only (PR_SET_PDEATHSIG); other systems have no
// equivalent, so a helper there relies on the plugin closing it on shutdown.
func dieWithParent(cmd *exec.Cmd) {}
