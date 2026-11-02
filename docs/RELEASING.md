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
- A running service checks for a newer release ten seconds after it starts and then once a day, but only when an update
  source is saved (`needsim update --repo ... --token ...`); with none it never touches the network. The dashboard shows
  the version and, when one exists, "version X is available. Stop NeedSim and run: needsim update", with a Check for
  updates button (`POST /api/v1/update/check`; status at `GET /api/v1/status`). The check verifies the release signature
  like `update --check` does, only reads, and a failure (offline, bad token) is shown without the token and never stops the
  service. `serve -no-update-check` turns it off. Installing stays manual, because the service must be stopped. Not yet
  tried against real GitHub, like the rest of the update flow.
- **Start at boot is opt-in and only for a server.** NeedSim never registers itself to start at login or boot. On a home
  server (Linux with systemd), `needsim service unit` prints a unit file (`-system -user NAME` for a system unit that
  starts at boot; without them a user unit, which with `loginctl enable-linger` also starts at boot). It installs and
  enables nothing; the printed instructions say where to save it. Not tried on a real systemd machine.
- **Using it from another machine on your network is opt-in too.** By default the service listens on loopback only.
  `needsim serve -allow-network -listen 0.0.0.0:7331` (or a private IP such as 192.168.1.10:7331; a public IP is
  refused) serves your local network, and `needsim service unit -allow-network` writes that into the unit. Then:
  - an access token is created in the data folder (`access-token`, mode 0600) and printed at start; `needsim service token`
    prints it again. Open `http://SERVER-IP:7331/?token=TOKEN` once in each browser: it stores the token in a cookie
    (HttpOnly, SameSite Strict) and redirects to a clean address. Scripts send `Authorization: Bearer TOKEN`.
  - every request needs the token, including the API and the live updates;
  - the address you type must be an IP on your network, or a name you gave with `-allow-host homeserver,homeserver.local`
    (names are checked because a name can be pointed at the service by an attacker's DNS; IP addresses cannot);
  - the connection is plain HTTP, so anyone who can watch your network can read the token: keep it on a trusted home
    network and never forward the port from your router. On Ubuntu, `sudo ufw allow from 192.168.1.0/24 to any port 7331`
    opens it for your network only. An SSH tunnel remains the safer way.
  Tested against the real network address on Linux; not tried with a second machine or from Windows.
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

Treat an engine bump as a new release. The steps, in order:

1. **Pin the new revision** (`worker/engine/engine.lock.json`) and build the engine from it (`needsim engine build`). The source tree lands in
   `<engine cache>/forever/<revision>/source`.
2. **See what the new source changes before writing anything:**
   `go run ./scripts/reference-fixtures` (add `-source DIR -revision SHA` to look at a checkout without pinning it). It rebuilds all 22 reference
   fixtures and the chest comparison from the upstream gear sets, APLs and build files and prints, per fixture, whether it is *unchanged*, only
   *reformatted*, or *changed* (and where: the rotation, the gear, a consumable), plus every upstream file whose checksum differs from the one
   its provenance recorded, with a nonzero exit if anything changed. A rotation or gear edit upstream shows up here and nowhere else.
3. **Review the constants.** Talents, consumables, spec options, race and professions are transcribed in `worker/refgen/recipes.go` from the upstream
   test file named in each provenance; when the report lists a test file (for example `sim/mage/mage_test.go`) as changed, open it and update the recipe.
   The Warlock builds take their setup from the build files and need no transcription.
4. **Write:** `go run ./scripts/reference-fixtures -write` rewrites the fixtures and the machine part of their provenance (checksums, revision). The
   descriptive provenance (the recipe, the upstream lines it matched) is kept and must be reviewed by hand.
5. **Regenerate the other derived data:** `scripts/worker-schema`, `scripts/talent-mapping`, `scripts/class-capabilities` and the engine build's effect list;
   regenerate the golden files with `UPDATE_GOLDEN=1 go test ./worker`; and check `ui/sim/player/specs/*.ts` statuses (a test compares them with the registry).
6. **Run the engine-gated tests** (`NEEDSIM_ENGINE_CACHE=... go test ./...`). They are what says a fixture still reproduces the engine: every recorded
   upstream line (the DPS, and for tanks TPS and DTPS) must match to five decimals, the full-buffs lines check the consumables, and the export parity
   tests check the converter. A recorded line that no longer matches means the upstream setup changed in a way the recipe does not yet follow.
7. Review the diff of everything generated, then release.

Not covered by the tool: the hand-built export fixtures in `fixtures/` (test inputs built from upstream gear sets and talent strings; if a gear set they use changed they
still convert, they just no longer mirror upstream), and the descriptive text of the provenance files. Unchanged schema, talent and class data means a routine bump;
changed data means the adapter needs attention before releasing.
