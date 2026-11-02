package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// runService prints a systemd unit that starts NeedSim at boot. It installs nothing and enables nothing: starting on
// startup is something to set up on a home server, not on a machine used by hand, so the person copies the output
// where they want it.
func runService(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "unit" {
		fmt.Fprintln(stderr, "Usage: needsim service unit [-system -user NAME] [-listen 127.0.0.1:7331] [-exe PATH]")
		return 2
	}
	flags := flag.NewFlagSet("service unit", flag.ContinueOnError)
	flags.SetOutput(stderr)
	system := flags.Bool("system", false, "write a system unit (starts at boot) instead of a user unit")
	user := flags.String("user", "", "the account a system unit runs as (required with -system)")
	listen := flags.String("listen", "127.0.0.1:7331", "loopback address to serve on")
	exe := flags.String("exe", "", "path of the needsim executable (default: this one)")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if err := validateListenAddress(*listen); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *exe == "" {
		path, err := os.Executable()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
		*exe = path
	}
	if !path.IsAbs(*exe) || strings.ContainsAny(*exe, " \t\n%$\"'\\") || strings.ContainsAny(*user, " \t\n%$\"'\\") {
		fmt.Fprintln(stderr, "The executable path must be absolute and free of spaces and special characters; pass -exe with such a path.")
		return 2
	}
	if *system && *user == "" {
		fmt.Fprintln(stderr, "A system unit needs the account to run as: -user NAME")
		return 2
	}
	if !*system && *user != "" {
		fmt.Fprintln(stderr, "-user only applies to a system unit")
		return 2
	}
	wanted, owner, where := "default.target", "", "~/.config/systemd/user/needsim.service"
	if *system {
		wanted, owner, where = "multi-user.target", "User="+*user+"\n", "/etc/systemd/system/needsim.service"
	}
	fmt.Fprintf(stdout, `[Unit]
Description=NeedSim local loot simulator
After=network.target

[Service]
%sExecStart=%s serve -listen %s
Restart=on-failure
RestartSec=5

[Install]
WantedBy=%s
`, owner, *exe, *listen, wanted)
	if *system {
		fmt.Fprintf(stderr, "\nSave this as %s, then: sudo systemctl daemon-reload && sudo systemctl enable --now needsim\n", where)
	} else {
		fmt.Fprintf(stderr, "\nSave this as %s, then: systemctl --user daemon-reload && systemctl --user enable --now needsim\n"+
			"A user unit starts when you log in; to start it at boot without logging in, also run: sudo loginctl enable-linger $USER\n", where)
	}
	fmt.Fprintln(stderr, "The service listens on loopback only, so reach the dashboard from another machine with an SSH tunnel (ssh -L 7331:127.0.0.1:7331 server).")
	fmt.Fprintln(stderr, "Stop it before updating (needsim update refuses while it runs), e.g. systemctl stop needsim, update, then start it again.")
	return 0
}
