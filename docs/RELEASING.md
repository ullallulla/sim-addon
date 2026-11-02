# Releasing NeedSim to friends

This is the maintainer's guide. Friends never need Go, `protoc` or a GitHub account: they get a
zip that contains the service, the prebuilt engine and the addon, and update it with one command.

## How it works

- You build **signed release packages** with `go run ./scripts/release`. It writes, to `dist/`, one zip
  per platform (Linux and Windows, 64-bit), `release.json` (version, platform packages and each
  zip's SHA-256) and `release.json.sig` (an ed25519 signature over those exact bytes).
- You upload those four files to a **GitHub release in a private repository**.
- A friend runs `needsim update`. It reads the latest release with a read-only token, **checks the
  signature before it trusts anything in the manifest**, checks the zip against the signed SHA-256,
  unpacks it next to the current version, starts it once to prove it runs, and only then switches to it.
  `needsim update --rollback` returns to the previous version. Old versions are pruned to the last three.
- Updates install side by side (`versions/<v>/`) and the `needsim` the friend starts hands over to the
  current one, so it works on Windows, where a running program cannot replace itself.
- The data folder (history, results, the saved token) is separate and survives updates.

## One-time setup

1. **Signing key.** `go run ./service/cmd/needsim release keygen` writes the private key outside the
   repository (in your user config folder) and prints the public key. Put the public key, one line, in
   `service/update/release.pub`, commit it, and **back up the private key**. Without that public key
   builds refuse every update ("this build has no release key"); without the private key you cannot
   publish updates that existing installs will accept.
2. **A private repository for releases only**, for example `needsim-releases`. Keep it separate from
   the source repository: the token you share can then read only the releases, not your source.
3. **A read-only token.** In GitHub: Settings → Developer settings → Fine-grained personal access
   tokens → Generate. Resource owner: you. Repository access: *Only select repositories* →
   the releases repository. Permission: *Contents → Read-only*. Choose an expiry (the maximum is one
   year; put the date in your calendar). One token can be given to all your friends, and you revoke
   or replace it in one place. Friends do not create their own tokens, and they do not need GitHub
   accounts: GitHub does not let outside collaborators use fine-grained tokens, and a classic token
   would be far too broad.
   *This token flow has been tested only against a simulated GitHub API in this repository, not
   against real GitHub. Do a first real `needsim update --check` yourself before telling friends.*
4. Friends run once: `needsim update --repo YOU/needsim-releases --token THE_TOKEN`. The token is
   stored in plain text in their data folder (`update.json`, mode 0600 on Linux; Windows does not
   enforce that), which the friends' guide tells them.

## Each release

1. Make sure the code is committed, the tests pass, and both engines are built:
   ```
   go run ./service/cmd/needsim engine build                      # Linux
   go run ./service/cmd/needsim engine build -target windows/amd64   # Windows (cross-compiled)
   ```
2. `go run ./scripts/release -version 0.3.0 -key PATH/TO/release.key`
   (the version must be newer than every installed one; `needsim update` never installs an older one).
3. Upload `dist/needsim-*.zip`, `dist/release.json` and `dist/release.json.sig` to a new release of the
   private repository tagged `v0.3.0`. Publishing is deliberately a manual step.
4. Run `needsim update --check` from an older install to confirm it sees the release.

## What was and was not checked

- Checked in this repository: the signature and checksum rules, extraction safety (path traversal,
  special files), the token never being sent to the host GitHub redirects downloads to or appearing in
  errors, side-by-side install, hand-over, rollback and refusing to update while the service runs; and
  a real end-to-end run on Linux with real binaries against a local stand-in for the GitHub API.
- Checked under **Wine on Linux** (not Windows): the Windows package's `needsim.exe` starts, finds its
  engine next to it from another directory with no flags, and imports the reference export to the same
  result as the Linux package (214.0 DPS at the same seed).
- **Not checked:** real GitHub; real Windows (including the hand-over launcher, which runs the active
  version as a child process there, and the update command, which has only been run on Linux); macOS is
  not supported.
- A release built without `-key` is unsigned and every install will refuse it.

## Updating the simulator engine

Treat an engine bump as a new release: pin the new upstream revision, regenerate the derived data
(`scripts/worker-schema`, `scripts/talent-mapping`, `scripts/class-capabilities`, and the engine build's
effect list), run the tests (including the gated ones with `NEEDSIM_ENGINE_CACHE`), and review the diff
of the generated files. Unchanged schema, talent and class data means a routine bump; changed data means
the adapter needs attention before releasing.
