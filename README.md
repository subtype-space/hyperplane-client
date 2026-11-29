# hyperplane-client
Client for hyperplane

## Install

### With the install script

Download the script, read it if you want to, and run it with your hyperplane URL:

```
curl -fsSLO https://raw.githubusercontent.com/subtype-space/hyperplane-client/main/install.sh
less install.sh
sudo bash install.sh https://hyperplane.example.com
```

The script does the manual steps below for you, with the latest release:

- With `apt-get` it installs the `.deb`, and with `dnf` the `.rpm`. Otherwise, or with `--binary`, it installs the standalone binary and the unit to the same paths as the package. Nothing tracks those two files, so to remove them, delete `/usr/bin/hpc` and `/usr/lib/systemd/system/hyperplane-client.service`.
- It checks the download against `SHA256SUMS`. If `cosign` is installed, it also verifies the signature (see [Verify a download](#verify-a-download)).
- It runs `hpc setup` with the options you give, so it takes the same options. Run it again to upgrade. It keeps your settings and the pairing.

The script runs as root, so run it from the downloaded file, not piped from `curl` into a shell. Then you run the same file that you can read.

### Manually

1. **Choose a package.** Use `.deb` on Debian and Ubuntu, and `.rpm` on Fedora, RHEL and Rocky. Use `amd64` / `x86_64` for Intel and AMD machines, and `arm64` / `aarch64` for ARM machines (`uname -m` shows which).
2. **Download it** from the [latest release](https://github.com/subtype-space/hyperplane-client/releases/latest). Before you install it, [verify the download](#verify-a-download).
3. **Install it:**

   ```
   sudo apt install ./hyperplane-client_0.1.0_amd64.deb      # Debian, Ubuntu
   sudo dnf install ./hyperplane-client-0.1.0-1.x86_64.rpm   # Fedora, RHEL, Rocky
   ```

4. **Set it up** with your hyperplane URL:

   ```
   sudo hpc setup https://hyperplane.example.com
   ```

   It prints a pairing code. Enter it on the Monitors page in hyperplane.

The package installs `/usr/bin/hpc` and the service `/usr/lib/systemd/system/hyperplane-client.service`. It does not start the client. `hpc setup` does that.

You get no automatic updates, because a downloaded package does not add a package repository. To upgrade, download the newer release and install it in the same way.

### hpc setup

`hpc setup` configures the service that the package installed. It does not install the service. Without the package, it stops and says so.

It writes the settings to `/etc/hyperplane-client/env`, sets up Docker access, enables and starts the service, and prints the pairing code.
It checks all settings before it changes a file. Run it again to change settings. It keeps the settings you do not give, other lines in the env file, and the existing pairing.

The URL can be a host name only, for example `hyperplane.example.com`. Then `https://` is used. For `localhost`, it uses `http://localhost:3000`.
Other settings are options, for example:

```
sudo hpc setup --client-id web-1 --docker-socket /run/user/1000/docker.sock https://hyperplane.example.com
```

The options are `--server-url`, `--client-id`, `--heartbeat-interval`, `--docker-socket`, `--ssl-cert-file` and `--insecure`. An empty value (`--client-id ""`) removes a setting. A value cannot contain a line break, a control character, a quote or a backslash. Run `hpc setup -h` to see all options.

`hpc setup` runs as root. It only writes the settings and controls the service. The client itself pairs and sends heartbeats as a non-root service.

### Status

```
sudo hpc status
```

`hpc status` shows the service's state and restart count, the binary version, the settings, Docker access, whether the client is paired, and the last heartbeat change. It changes nothing. If the service runs an older binary than the installed one, it says so. If the service is not running, it shows the last log lines, which give the reason. Without `sudo`, it cannot read the settings or the token, and it says so.

`hpc` without a command does not show the service. It starts another client in the foreground. An unknown command, for example `hpc stats`, is an error.

### Upgrade and removal

- An upgrade restarts a running client on the new binary. Settings and pairing stay.
- `apt remove` or `dnf remove` stops and disables the service. Settings and pairing stay, so a later install and `sudo hpc setup` continue with the same pairing.
- `apt purge` also deletes `/etc/hyperplane-client/env`, the `hpc setup` override and the pairing token.

### Verify a download

Each release has a `SHA256SUMS` file for all its files, and a signature for that file, `SHA256SUMS.sigstore.json`. There are two different checks:

- **Checksum:** this finds a damaged or incomplete download. It does not show who made the file. Anyone who can change the file can also change `SHA256SUMS`.

  ```
  sha256sum --ignore-missing -c SHA256SUMS
  ```

- **Signature:** this shows that `SHA256SUMS` comes from this repository's release workflow. Then the checksum shows that your file is the one in that list. You need [cosign](https://docs.sigstore.dev/cosign/system_config/installation/):

  ```
  VERSION=v0.1.0
  cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-identity "https://github.com/subtype-space/hyperplane-client/.github/workflows/release.yml@refs/tags/$VERSION"
  sha256sum --ignore-missing -c SHA256SUMS
  ```

How the signature works: no signing key is stored anywhere. For each release, GitHub Actions gets a short-lived Sigstore certificate, and the certificate names this repository, the workflow file and the tag. The workflow signs `SHA256SUMS` with it, and the signature goes into the public Sigstore log. `cosign verify-blob` checks the certificate, the log entry and the identity in the command. You trust GitHub to give that identity only to `release.yml` in this repository. The release workflow runs the same check before it publishes.

A package runs its install scripts as root, as all packages do. Verification shows where a package comes from. It does not make the package safe to run.

### From source

You need Go 1.25 or later, `make` and `git`. The first `make packages` also downloads the package tool [nFPM](https://nfpm.goreleaser.com) and a newer Go toolchain if nFPM needs one, so it needs network access.

```
git clone https://github.com/subtype-space/hyperplane-client.git
cd hyperplane-client
make packages
```

`dist/` then has the same files as a release, for this checkout. You can build on another machine, for example a Mac, and copy the package to the Linux machine. Then install it and set it up as in [Install](#install), for example:

```
sudo apt install ./dist/hyperplane-client_0.0.0~*_amd64.deb
sudo hpc setup https://hyperplane.example.com
```

The version comes from the latest git tag. With no tag, it is `0.0.0~<commit>`.

### Standalone binary

Each release also has the binary alone (`hpc-linux-amd64`, `hpc-linux-arm64`) and the unit (`hyperplane-client.service`). `make linux` builds the binaries in `bin/`. On a machine with systemd but no `apt-get` or `dnf`, the [install script](#with-the-install-script) installs both and runs `hpc setup`.

To run the binary without a service, for example to test it:

```
chmod +x hpc-linux-amd64
./hpc-linux-amd64 --server-url https://hyperplane.example.com
```

Limits of the binary alone:

- It runs in the foreground, as your user, until you stop it. Nothing starts it again at boot or after a crash.
- `hpc setup` does not work with it, because there is no service. Give settings as options (`--help` shows them) or as environment variables.
- It saves its token to `./token`. Use `--token-file` to change that.
- It sends the container list only if your user can read the Docker socket.
- Nothing upgrades or removes it.

### Move from the old install.sh

Before v0.1.0, `install.sh` installed `/usr/local/bin/hpc` and `/etc/systemd/system/hyperplane-client.service`, which come before the package's binary and unit. To move to the package, run the [install script](#with-the-install-script) again with no options. Or install the package by hand, then run:

```
sudo /usr/bin/hpc setup
```

Use the full path, because `/usr/local/bin/hpc` comes first in `PATH`. The install script does this for you. `hpc setup` removes the old unit, binary and `rootless-docker.conf` override only if they are exactly as `install.sh` wrote them. The env file and the pairing token stay.

If you changed one of those files, `hpc setup` stops before it changes anything and tells you what to do: move your changes into an override (`sudo systemctl edit hyperplane-client`), remove the old file, and run `hpc setup` again.

## Pairing

On first start the client prints a code. Enter it on the Monitors page in hyperplane.
The client saves its token to `$STATE_DIRECTORY/token` (`/var/lib/hyperplane-client/token` under systemd).
hyperplane replaces the token once a day. If an old token is used again, hyperplane revokes the client.
To pair again, delete the token file and restart the client.

## HTTPS

`HYPERPLANE_SERVER_URL` must use `https://`. Plain `http://` is only allowed for `localhost`.

If hyperplane uses a self-signed certificate or a private CA, copy the CA certificate to the machine and run:

```
sudo hpc setup --ssl-cert-file /etc/hyperplane-client/ca.pem
```

The client then trusts only that CA. The client does not run as root, so the file and its parent directories must be accessible to the service. For a file that holds only the certificate, `chmod 644` is one way to do that. A file in a home directory will not work, because the service cannot see home directories. If the client cannot read the file, it stops and says so.

For testing only, `--insecure` (or `HYPERPLANE_INSECURE=true` in the env file) skips the certificate check. Then anyone between the client and hyperplane can read the token.

## Docker containers

If the machine has a Docker socket, each heartbeat also sends the container list (`GET /containers/json?all=true`). hyperplane shows it on the Containers page.
The client only reads from the socket. It sends only the Compose project and service labels, and at most 150 containers.
The default socket is `/var/run/docker.sock`. To use a different socket, run:

```
sudo hpc setup --docker-socket /run/user/1000/docker.sock
```

If the socket does not exist or cannot be read, the client sends no container list, and hyperplane does not show the machine as a Docker host. CPU, memory and disk are reported either way.

## Privileges

The client does not run as root. systemd starts it as a throwaway user (`DynamicUser=yes`), and no account is created. The pairing token is in `/var/lib/hyperplane-client/token`, which systemd keeps readable by that user.

The client only sends. It does not listen on a port, and hyperplane cannot send it commands.

To read the container list, `hpc setup` puts the client in the `docker` group, in `/etc/systemd/system/hyperplane-client.service.d/setup.conf`. If the machine has no `docker` group, there is no override and the client sends no container list. That group can control Docker, which is the same as root on the machine. The client only reads, but that limit is in its code, not in Docker. A compromised client could still control Docker.

### Rootless Docker

A rootless socket (`/run/user/<uid>/docker.sock`) can only be opened by its user. `hpc setup` then runs the client as that user instead:

- with no extra groups from the unit (the user's own groups still apply)
- with `/home`, `/root` and `/run/user` hidden, except that user's runtime directory `/run/user/<uid>`

`hpc setup` stops if that user is in the `docker` group, because the client would then also have the rootful socket. It also stops unless lingering is on for that user (`loginctl enable-linger <user>`). Lingering starts the user's systemd instance at boot, which creates `/run/user/<uid>`, and the client starts after it. The client then picks up the socket whenever rootless Docker starts.

The client can then control that user's containers, and can read and write what that user can outside the hidden directories. The settings are in `/etc/systemd/system/hyperplane-client.service.d/setup.conf`. `hpc setup` writes that file again each time it runs, so do not edit it. Put your own changes in another file in that directory.

## Logs

The client logs to the systemd journal (`journalctl -u hyperplane-client`). It logs at startup, during pairing, and when something changes, for example when heartbeats start failing or work again. It does not log each heartbeat, so a running client adds almost nothing to the journal.

journald also caps its own total size (by default 10% of the file system, at most 4 GB). To set a lower cap, set `SystemMaxUse=` in `/etc/systemd/journald.conf`.

## License

Apache License 2.0. See [LICENSE](LICENSE).
