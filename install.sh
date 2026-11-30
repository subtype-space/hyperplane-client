#!/bin/bash
# Installs the latest hyperplane-client release from GitHub, then runs hpc setup
# with the arguments given. Run it again to upgrade.
#   curl -fsSLO https://raw.githubusercontent.com/subtype-space/hyperplane-client/main/install.sh
#   sudo bash install.sh [--binary] [hpc setup options] https://hyperplane.example.com
#   bash install.sh [hpc setup options] https://hyperplane.example.com   (user install)
# As root: the .deb (apt) or .rpm (dnf), else the standalone binary and unit.
# As a user: the binary in ~/.local/bin and a user unit, which runs as you.
# It only automates the manual steps in the README: download, verify, install, hpc setup.
set -euo pipefail

REPO="subtype-space/hyperplane-client"
DL="https://github.com/$REPO/releases/download"

case "$(uname -m)" in
    x86_64) DEB_ARCH=amd64 RPM_ARCH=x86_64 ;;
    aarch64|arm64) DEB_ARCH=arm64 RPM_ARCH=aarch64 ;;
    *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

# The latest release's tag, from the redirect of /releases/latest
TAG="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest")"
TAG="${TAG##*/}"
case "$TAG" in v[0-9]*) ;; *) echo "Could not find the latest release of $REPO" >&2; exit 1 ;; esac
V="${TAG#v}"

# --binary: the standalone binary and unit even where a package would work
BINARY=""
ARGS=()
for a in "$@"; do
    if [ "$a" = --binary ]; then BINARY=1; else ARGS+=("$a"); fi
done

UNIT=hyperplane-client.service
HPC=/usr/bin/hpc
if [ "$(id -u)" -ne 0 ]; then
    # A user install: no root, and nothing outside this user's home
    HPC="$HOME/.local/bin/hpc"
    FILES="hpc-linux-$DEB_ARCH hyperplane-client.user.service"
    echo "Not root, so this is a user install for $(id -un). For the system service, run it with sudo."
    install_files() {
        mkdir -p "$HOME/.local/bin"
        install -m 0755 "$TMP/hpc-linux-$DEB_ARCH" "$HPC.new" && mv "$HPC.new" "$HPC"
        echo "Installed $HPC"
        if command -v systemctl >/dev/null; then
            install -D -m 0644 "$TMP/hyperplane-client.user.service" "$HOME/.config/systemd/user/$UNIT"
            echo "Installed ~/.config/systemd/user/$UNIT"
            if ! systemctl --user daemon-reload; then
                echo "Cannot reach your systemd user instance. Log in as $(id -un) directly (ssh or console), not with su or sudo -u, and run this again." >&2
                exit 1
            fi
        fi
    }
elif [ -z "$BINARY" ] && command -v apt-get >/dev/null; then
    FILES="hyperplane-client_${V}_${DEB_ARCH}.deb"
    install_files() { apt-get install -y "$TMP/$FILES"; }
elif [ -z "$BINARY" ] && command -v dnf >/dev/null; then
    FILES="hyperplane-client-${V}-1.${RPM_ARCH}.rpm"
    install_files() { dnf install -y "$TMP/$FILES"; }
else
    # --binary, or no package manager we know: the binary and unit go where the package
    # puts them, so hpc setup works the same. Nothing tracks these two files.
    FILES="hpc-linux-$DEB_ARCH $UNIT"
    install_files() {
        install -m 0755 "$TMP/hpc-linux-$DEB_ARCH" /usr/bin/hpc.new && mv /usr/bin/hpc.new /usr/bin/hpc
        echo "Installed /usr/bin/hpc"
        if command -v systemctl >/dev/null; then
            install -D -m 0644 "$TMP/$UNIT" "/usr/lib/systemd/system/$UNIT"
            systemctl daemon-reload
            echo "Installed /usr/lib/systemd/system/$UNIT"
        fi
    }
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
chmod 755 "$TMP" # apt reads local packages as its _apt user

echo "Downloading $FILES ($TAG)..."
for f in $FILES SHA256SUMS SHA256SUMS.sigstore.json; do
    curl -fsSL "$DL/$TAG/$f" -o "$TMP/$f"
done

# Signature, if cosign is here: SHA256SUMS comes from this repo's release workflow at this tag
if command -v cosign >/dev/null; then
    cosign verify-blob "$TMP/SHA256SUMS" --bundle "$TMP/SHA256SUMS.sigstore.json" \
        --certificate-oidc-issuer https://token.actions.githubusercontent.com \
        --certificate-identity "https://github.com/$REPO/.github/workflows/release.yml@refs/tags/$TAG"
else
    echo "cosign not found: checking the checksum only. That finds a damaged download, not a changed one."
fi
for f in $FILES; do
    (cd "$TMP" && grep " $f\$" SHA256SUMS | sha256sum -c -)
done

install_files

if ! command -v systemctl >/dev/null; then
    echo "No systemd here, so there is no service. Run hpc in the foreground: $HPC --server-url URL"
    exit 0
fi
# Full path: an old install.sh binary in /usr/local/bin comes first in PATH,
# and ~/.local/bin may not be in PATH at all
exec "$HPC" setup ${ARGS[@]+"${ARGS[@]}"}
