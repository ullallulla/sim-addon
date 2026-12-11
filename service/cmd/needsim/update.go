package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"needsim/service/store"
	"needsim/service/update"
)

// defaultUpdateRepo is set by release builds (for example "ullallulla/sim-addon")
// so friends can run `needsim update` against a public GitHub repo with no setup.
// Empty in development builds, which never contact GitHub unless a source is saved.
var defaultUpdateRepo = ""

// updateEnvironment is everything `needsim update` touches outside its arguments,
// so tests can point it at temporary folders and a fake release server.
type updateEnvironment struct {
	executable string
	public     func() (ed25519.PublicKey, error)
	goos       string
	goarch     string
}

func realUpdateEnvironment() (updateEnvironment, error) {
	executable, err := os.Executable()
	if err != nil {
		return updateEnvironment{}, err
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	return updateEnvironment{executable: executable, public: update.PublicKey, goos: runtime.GOOS, goarch: runtime.GOARCH}, nil
}

func runUpdate(args []string, stdout, stderr io.Writer) int {
	environment, err := realUpdateEnvironment()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return runUpdateIn(environment, args, stdout, stderr)
}

func runUpdateIn(environment updateEnvironment, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("update", flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "only report whether a newer version exists")
	rollback := flags.Bool("rollback", false, "return to the previous version")
	repo := flags.String("repo", "", "release repository, OWNER/REPO (saved for next time)")
	token := flags.String("token", "", "optional read-only GitHub token for a private repository (saved in plain text for next time)")
	api := flags.String("api", "", "GitHub API root (for testing)")
	dataDir := flags.String("data-dir", store.DefaultDir(), "data directory, where the update settings are kept")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintln(stderr, "update takes no positional arguments")
		return 2
	}
	configPath := filepath.Join(*dataDir, "update.json")
	if *repo != "" || *token != "" {
		source := effectiveSource(configPath)
		if *repo != "" {
			source.Repo = *repo
			if *token == "" {
				source.Token = ""
			}
		}
		if *token != "" {
			source.Token = *token
		}
		if err := source.Validate(); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		if err := saveSource(configPath, source); err != nil {
			fmt.Fprintln(stderr, "Could not save the update settings:", err)
			return 1
		}
		if source.Token != "" {
			fmt.Fprintf(stdout, "Saved the update source %s (the token is stored in plain text in %s).\n", source.Repo, configPath)
		} else {
			fmt.Fprintf(stdout, "Saved the update source %s.\n", source.Repo)
		}
		if !*check && !*rollback {
			return 0
		}
	}

	install := update.FindInstall(environment.executable)
	previous := install.Current()
	running := installedVersion(install)
	if pid, busy := store.InUse(*dataDir); busy && !*check {
		fmt.Fprintf(stderr, "The NeedSim service is running (process %d). Stop it first, then update.\n", pid)
		return 1
	}

	if *rollback {
		to, err := install.Rollback()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		display := to
		if display == "" {
			display = install.BaseVersion() + " (the version this folder was unpacked as)"
		}
		fmt.Fprintf(stdout, "Rolled back to %s. Start NeedSim again to use it.\n", display)
		if install.AddonChanged(previous, to) {
			fmt.Fprintf(stdout, "The WoW addon differs in this version. Copy %s into your WoW Interface/AddOns/ folder.\n", install.AddonDir(to))
		}
		return 0
	}

	source := effectiveSource(configPath)
	if source.Repo == "" {
		fmt.Fprintln(stderr, "No update source is set. Run: needsim update --repo OWNER/REPO (add --token TOKEN for a private repository)")
		return 1
	}
	if *api != "" {
		source.API = *api
	}
	public, err := environment.public()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	client := &update.Client{Source: source}
	release, err := client.Latest(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "Could not check for updates:", err)
		return 1
	}
	manifest, err := client.Manifest(ctx, release, public)
	if err != nil {
		fmt.Fprintln(stderr, "Refusing this release:", err)
		return 1
	}
	newer, err := isNewer(manifest.Version, running)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if !newer {
		fmt.Fprintf(stdout, "Up to date (%s).\n", running)
		return 0
	}
	if *check {
		fmt.Fprintf(stdout, "Version %s is available (you have %s). Run: needsim update\n", manifest.Version, running)
		return 0
	}
	if install.Installed(manifest.Version) {
		// Left installed by a rollback: switch back to it rather than download it again.
		fmt.Fprintf(stdout, "Version %s is already installed here; switching back to it.\n", manifest.Version)
	} else {
		asset, ok := manifest.AssetFor(environment.goos, environment.goarch)
		if !ok {
			fmt.Fprintf(stderr, "Release %s has no package for %s/%s.\n", manifest.Version, environment.goos, environment.goarch)
			return 1
		}
		fmt.Fprintf(stdout, "Downloading %s (%d MB)…\n", asset.Name, asset.Size/(1<<20))
		data, err := client.Package(ctx, release, asset)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err := install.Unpack(data, manifest.Version); err != nil {
			fmt.Fprintln(stderr, "Could not install:", err)
			return 1
		}
	}
	// A cheap proof that the version runs, on this platform, before switching to it.
	if environment.goos == runtime.GOOS && environment.goarch == runtime.GOARCH {
		output, err := exec.CommandContext(ctx, install.Executable(manifest.Version), "version").Output()
		if err != nil || strings.TrimSpace(string(output)) != manifest.Version {
			_ = os.RemoveAll(filepath.Dir(install.Executable(manifest.Version)))
			fmt.Fprintf(stderr, "Version %s did not start correctly (%v); it was removed and nothing changed.\n", manifest.Version, err)
			return 1
		}
	}
	if err := install.Activate(manifest.Version); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	addonChanged := install.AddonChanged(previous, manifest.Version)
	install.Prune(3)
	fmt.Fprintf(stdout, "Updated %s → %s. Start NeedSim again to use it (needsim update --rollback goes back).\n", running, manifest.Version)
	if addonChanged {
		fmt.Fprintf(stdout, "The WoW addon changed in this version. Copy %s into your WoW Interface/AddOns/ folder.\n", install.AddonDir(manifest.Version))
	}
	return 0
}

// installedVersion is the version that will run: the active update, or the base.
func installedVersion(install update.Install) string {
	if current := install.Current(); current != "" {
		return current
	}
	if base := install.BaseVersion(); base != "" {
		return base
	}
	return version
}

// isNewer treats an unversioned development build as older than any release.
func isNewer(candidate, running string) (bool, error) {
	if _, err := update.Compare(running, running); err != nil {
		running = "0.0.0"
	}
	order, err := update.Compare(candidate, running)
	return order > 0, err
}

func readSource(path string) update.Source {
	var source update.Source
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &source)
	}
	return source
}

func effectiveSource(path string) update.Source {
	source := readSource(path)
	if source.Repo == "" && defaultUpdateRepo != "" {
		source.Repo = defaultUpdateRepo
	}
	return source
}

func saveSource(path string, source update.Source) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(source, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// runRelease holds the maintainer-only commands.
func runRelease(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "keygen" {
		fmt.Fprintln(stderr, "Usage: needsim release keygen [-out <private key file>]")
		return 2
	}
	flags := flag.NewFlagSet("release keygen", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configDir, _ := os.UserConfigDir()
	out := flags.String("out", filepath.Join(configDir, "needsim-release", "release.key"), "where to write the private key (outside the repository)")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	public, err := update.GenerateKey(*out)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "Private key written to %s. Keep it secret and backed up; never commit it.\n\n", *out)
	fmt.Fprintf(stdout, "Public key (put this single line in service/update/release.pub and commit it):\n%s\n\n", public)
	fmt.Fprintf(stdout, "Sign releases with: go run ./scripts/release -version X.Y.Z -key %s\n", *out)
	return 0
}
