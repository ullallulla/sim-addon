package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"needsim/service/store"
)

// validateNetworkListenAddress accepts, besides loopback, an address on this machine's own network: a private or
// link-local IP, or 0.0.0.0 / [::] (every interface, which the service says out loud when it starts). A public IP is
// refused: the service has no login beyond one shared token and is not meant for the internet.
func validateNetworkListenAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("listen address must include an IP and port: %w", err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()) {
		return fmt.Errorf("with -allow-network the listen address must be a private network IP such as 192.168.1.10, or 0.0.0.0 for every interface; a public address is refused")
	}
	if number, err := strconv.Atoi(port); err != nil || number < 0 || number > 65535 {
		return fmt.Errorf("listen port must be an integer between 0 and 65535")
	}
	return nil
}

func listensBeyondLoopback(address string) bool {
	host, _, _ := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	return ip != nil && !ip.IsLoopback()
}

// accessToken is the shared secret for network access, kept in the data folder so a saved link keeps working across
// restarts. It is created on first use, readable only by the owner.
func accessToken(dataDir string) (string, error) {
	path := filepath.Join(dataDir, "access-token")
	if data, err := os.ReadFile(path); err == nil {
		if token := strings.TrimSpace(string(data)); len(token) >= 32 {
			return token, nil
		}
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", err
	}
	return token, os.WriteFile(path, []byte(token+"\n"), 0o600)
}

// splitHosts reads a comma-separated list of host names, dropping blanks.
func splitHosts(list string) []string {
	var hosts []string
	for _, name := range strings.Split(list, ",") {
		if name = strings.TrimSpace(name); name != "" {
			hosts = append(hosts, name)
		}
	}
	return hosts
}

func runServiceToken(args []string, stdout, stderr io.Writer) int {
	dataDir := store.DefaultDir()
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-data-dir" {
			dataDir = args[i+1]
		}
	}
	token, err := accessToken(dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, token)
	return 0
}
