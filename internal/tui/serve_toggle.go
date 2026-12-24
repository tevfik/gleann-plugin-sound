package tui

import (
	"fmt"
	"os"
)

// DefaultServePort is the port gleann's plugins.json entry points at.
const DefaultServePort = 8767

// ServeArgs are the command-line arguments of the background plugin server:
// the port and whatever flags the user gave (explicit). The saved settings are
// not among them: the server reads sound.json when it starts, and an argument
// would keep beating the file after the user changed it.
func ServeArgs(explicit ...string) []string {
	return append([]string{"plugin-serve", "--port", fmt.Sprint(DefaultServePort)}, explicit...)
}

// serveMenuItem is the Serve menu entry with its live on/off state.
func serveMenuItem() menuItem {
	if ServeEnabled() {
		return menuItem{title: "Serve (Disable)", desc: "Plugin server is running and starts at login — select to stop & disable", icon: "⏹ ", screen: ScreenServe}
	}
	return menuItem{title: "Serve (Enable)", desc: "Run the gleann plugin server in the background, starting at login", icon: "🔌", screen: ScreenServe}
}

// runServeToggle enables or disables the background server, then waits for enter.
func runServeToggle() {
	fmt.Println()
	if ServeEnabled() {
		fmt.Println("⏹  Stopping and disabling the plugin server...")
		if err := DisableServe(); err != nil {
			fmt.Printf("✗ Error: %v\n", err)
		} else {
			fmt.Println("✓ Plugin server stopped; it will no longer start at login.")
		}
	} else {
		fmt.Println("🔌 Enabling the plugin server in the background...")
		if err := EnableServe(ServeArgs()); err != nil {
			fmt.Printf("✗ Error: %v\n", err)
		} else {
			fmt.Printf("✓ Plugin server running on :%d and will start at login.\n", DefaultServePort)
			fmt.Println("  It reads sound.json when it starts: disable and enable it here after changing settings.")
			fmt.Println("  Linux logs: journalctl --user -u gleann-plugin-sound-serve -f")
		}
	}
	fmt.Println("\nPress enter to return to menu...")
	buf := make([]byte, 1)
	_, _ = os.Stdin.Read(buf)
}
