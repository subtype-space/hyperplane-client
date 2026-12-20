# hyperplane-client

hyperplane-client is a read-only monitoring daemon that sends VM metrics back to the hyperplane service. Enabling the Docker integration will let hyperplane examine container logs. While utilizing qemu-guest-agent works, Proxmox-backed VMs may report RAM utilization discrepancies, showing high RAM utilization when in reality it's just cache while the actual utilization numbers are much lower.

The following is reported by hyperplane-client:

- CPU, memory, disk utilization
- If enabled, Docker containers and their configuration
- If enabled, container logs

## Install

Download the install script, read it if you want to, and run it.

```
curl -fsSLO https://raw.githubusercontent.com/subtype-space/hyperplane-client/main/install.sh
sudo bash install.sh https://hyperplane.example.com
```

The script installs the latest release and runs `hpc setup`, which prints a pairing code. Enter the code on the Monitors page in hyperplane. Run the script again to upgrade or to reconfigure the client.

There are two kinds of install.

| | System service | User install |
| --- | --- | --- |
| Command | `sudo bash install.sh URL` | `bash install.sh URL` (no sudo) |
| Installs | the `.deb` (apt) or `.rpm` (dnf), else the binary | the binary, in `~/.local/bin` |
| Runs as | a temporary user that systemd makes | you, with your permissions |
| Starts | at boot | at login. For boot, run `sudo loginctl enable-linger $USER` once |
| Use it for | most machines | rootless Docker, or no root access |

With `sudo`, `--binary` installs the binary and unit instead of a package.

### Without the script

Download a package from the [latest release](https://github.com/subtype-space/hyperplane-client/releases/latest), then:

```
sudo apt install ./hyperplane-client_*_amd64.deb      # or: sudo dnf install ./hyperplane-client-*.x86_64.rpm
sudo hpc setup https://hyperplane.example.com
```

Use `arm64` / `aarch64` on ARM machines.

### In the foreground

The release also has the binary alone (`hpc-linux-amd64`, `hpc-linux-arm64`). It runs as you until you stop it, and nothing restarts it.

```
chmod +x hpc-linux-amd64
nohup ./hpc-linux-amd64 --server-url https://hyperplane.example.com --token-file ~/.hpc-token > ~/hpc.log 2>&1 &
```

The pairing code is in `~/hpc.log`.

### From source

You need Go 1.25 or later, `make` and `git`.

```
git clone https://github.com/subtype-space/hyperplane-client.git
cd hyperplane-client
make packages    # dist/: the same files as a release
```

## Docker

Docker access is off by default. To turn it on, add `--docker` to `install.sh` or `hpc setup`. To turn it off, use `--docker=false`.

- **System service:** `--docker` gives the service the `docker` group, for `/var/run/docker.sock`. That group can control Docker, which is the same as root on the machine. `hpc setup` sets up only that standard socket. The service cannot see home directories, so for another socket, give it access yourself in another file in `hyperplane-client.service.d/`.
- **User install:** `hpc` uses your own permissions. `hpc setup` does not add or remove groups. The socket is your rootless one, `/run/user/<uid>/docker.sock`. If you are in the `docker` group, you can use `--docker-socket /var/run/docker.sock` instead.

`hpc setup` checks the socket:

- If you cannot open it, setup stops and says why.
- If Docker is not running yet, setup continues. `hpc` sends host metrics, and adds containers when Docker starts.
- With Docker on, `hpc` also keeps one request open to hyperplane. hyperplane uses it to ask for the recent logs of one container, at most 2,000 lines and 1 MB. This is the only thing hyperplane can ask for. `hpc` still only dials out and does not listen on a port.

If you install Docker after you set up the system service, run `sudo hpc setup` again.

## Options

`hpc setup` saves options in the settings file. Options you do not give keep their values. An empty value (`--client-id ""`) removes a setting.

| Option | Default | |
| --- | --- | --- |
| `SERVER_URL` | | The hyperplane URL. Without `https://`, it is added. |
| `--client-id` | host name | The name of this machine in hyperplane. |
| `--heartbeat-interval` | `30s` | How often `hpc` sends a heartbeat. |
| `--docker` | off | Send the container list, and answer hyperplane's requests for container logs. |
| `--docker-socket` | see [Docker](#docker) | The Docker socket. |
| `--ssl-cert-file` | system CAs | A CA certificate to trust, for a private CA. |
| `--insecure` | off | Do not check the certificate. For testing only. |

In the foreground, the same options work with `hpc`, also as environment variables (`HYPERPLANE_SERVER_URL`, `HYPERPLANE_DOCKER=true` and so on, see `hpc -h`). Use `SSL_CERT_FILE` instead of `--ssl-cert-file`, and `--token-file` to choose where the token is saved.

## Files

| | System service | User install |
| --- | --- | --- |
| Binary | `/usr/bin/hpc` | `~/.local/bin/hpc` |
| Service | `/usr/lib/systemd/system/hyperplane-client.service` | `~/.config/systemd/user/hyperplane-client.service` |
| Settings | `/etc/hyperplane-client/env` | `~/.config/hyperplane-client/env` |
| Token | `/var/lib/hyperplane-client/token` | `~/.local/state/hyperplane-client/token` |
| Docker access | `/etc/systemd/system/hyperplane-client.service.d/setup.conf` | none |

`hpc setup` writes the settings file and `setup.conf`. You can add your own lines to the settings file. Do not edit `setup.conf` or the service file. Put your own service changes in another file in `hyperplane-client.service.d/`.

The system service can write only to its token directory due to sandboxing. That is why it has no `--token-file`.

## Status and logs

```
hpc status     # with sudo for the system service
```

It shows whether the service runs, its settings, Docker access, pairing and the last heartbeat change.

Logs are in the journal: `journalctl -u hyperplane-client`, or `journalctl --user -u hyperplane-client` for a user install.

## Pairing

hyperplane replaces the token once a day. If an old token is used again, hyperplane revokes the client. To pair again, delete the token file and restart the service.

## HTTPS

The URL must use `https://`, except for `localhost`. For a self-signed certificate or a private CA, copy the CA certificate to the machine and run `sudo hpc setup --ssl-cert-file /etc/hyperplane-client/ca.pem`. The service must be able to read the file, so do not put it in a home directory.

## Verify a download

Each release has `SHA256SUMS` and its signature, `SHA256SUMS.sigstore.json`. The install script checks the checksum, and the signature if `cosign` is installed.

```
sha256sum --ignore-missing -c SHA256SUMS
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity "https://github.com/subtype-space/hyperplane-client/.github/workflows/release.yml@refs/tags/v0.2.0"
```

The checksum finds a damaged download. The signature shows that `SHA256SUMS` comes from this repository's release workflow.

## Upgrade and removal

- Upgrade: run the install script again, or install the newer package. A running service restarts on the new binary.
- `apt remove` / `dnf remove` stops the service. Settings and pairing stay.
- `apt purge` also deletes the settings, `setup.conf` and the token.
- User install: `systemctl --user disable --now hyperplane-client`, then delete the files in [Files](#files).

## License

Apache License 2.0. See [LICENSE](LICENSE).
