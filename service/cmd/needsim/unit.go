package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// runService prints a systemd unit that starts NeedSim at boot. It installs nothing and enables nothing: starting on
// startup is something to set up on a home server, not on a machine used by hand, so the person copies the output
// where they want it.
func runService(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "unit" {
		fmt.Fprintln(stderr, "Usage: needsim service unit [-system -user NAME] [-allow-network [-allow-host NAMES]] [-listen 127.0.0.1:7331] [-exe PATH]")
		return 2
	}
	flags := flag.NewFlagSet("service unit", flag.ContinueOnError)
	flags.SetOutput(stderr)
	system := flags.Bool("system", false, "write a system unit (starts at boot) instead of a user unit")
	user := flags.String("user", "", "the account a system unit runs as (required with -system)")
	listen := flags.String("listen", "127.0.0.1:7331", "loopback address to serve on")
	network := flags.Bool("allow-network", false, "serve other machines on your local network (needs an access token, printed by: needsim service token)")
	hosts := flags.String("allow-host", "", "host names to answer to over the network, comma-separated")
	exe := flags.String("exe", "", "path of the needsim executable (default: this one)")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	validate := validateListenAddress
	if *network {
		validate = validateNetworkListenAddress
	}
	if err := validate(*listen); err != nil {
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
	if !filepath.IsAbs(*exe) || strings.ContainsAny(*exe, " \t\n%$\"'\\") || strings.ContainsAny(*user, " \t\n%$\"'\\") || strings.ContainsAny(*hosts, " \t\n%$\"'\\;") {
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
	extra := ""
	if *network {
		extra = " -allow-network"
		if *hosts != "" {
			extra += " -allow-host " + *hosts
		}
	}
	wanted, owner, where := "default.target", "", "~/.config/systemd/user/needsim.service"
	if *system {
		wanted, owner, where = "multi-user.target", "User="+*user+"\n", "/etc/systemd/system/needsim.service"
	}
	fmt.Fprintf(stdout, `[Unit]
Description=NeedSim local loot simulator
After=network.target

[Service]
%sExecStart=%s serve%s -listen %s
Restart=on-failure
RestartSec=5

[Install]
WantedBy=%s
`, owner, *exe, extra, *listen, wanted)
	if *system {
		fmt.Fprintf(stderr, "\nSave this as %s, then: sudo systemctl daemon-reload && sudo systemctl enable --now needsim\n", where)
	} else {
		fmt.Fprintf(stderr, "\nSave this as %s, then: systemctl --user daemon-reload && systemctl --user enable --now needsim\n"+
			"A user unit starts when you log in; to start it at boot without logging in, also run: sudo loginctl enable-linger $USER\n", where)
	}
	if *network {
		fmt.Fprintln(stderr, "Network access is on: read the access token with `needsim service token` on the server and open http://SERVER-IP:7331/?token=TOKEN once in each browser. Allow the port only on your home network (for example sudo ufw allow from 192.168.1.0/24 to any port 7331).")
	} else {
		fmt.Fprintln(stderr, "The service listens on loopback only; add -allow-network to serve your local network, or use an SSH tunnel (ssh -L 7331:127.0.0.1:7331 server).")
	}
	fmt.Fprintln(stderr, "Stop it before updating (needsim update refuses while it runs), e.g. systemctl stop needsim, update, then start it again.")
	return 0
}
