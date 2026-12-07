//go:build linux

package tcasr

import (
	"os/exec"
	"syscall"
)

// dieWithParent makes the kernel kill the helper when the plugin process
// goes away, so a crash never leaves a helper behind, loading a model that
// nobody will use. (Pdeathsig is tied to the thread that started the
// process; the Go runtime keeps its threads for the life of the process
// unless a goroutine locks one and exits.)
func dieWithParent(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
