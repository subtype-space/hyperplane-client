#!/bin/sh
# deb: "configure" on install and upgrade. rpm: 1 on install, 2 on upgrade.
command -v systemctl >/dev/null || exit 0
# Docker became opt-in (HYPERPLANE_DOCKER=true). A service that already had
# Docker access keeps it.
env=/etc/hyperplane-client/env
if [ -e "$env" ] && ! grep -q '^HYPERPLANE_DOCKER=' "$env" && grep -qs -e '^SupplementaryGroups=docker$' -e '^User=' \
    /etc/systemd/system/hyperplane-client.service.d/setup.conf \
    /etc/systemd/system/hyperplane-client.service.d/rootless-docker.conf /etc/systemd/system/hyperplane-client.service; then
    [ -z "$(tail -c1 "$env")" ] || echo >>"$env"
    echo HYPERPLANE_DOCKER=true >>"$env"
fi
systemctl daemon-reload
# Restarts a running client on the new binary after an upgrade.
# A fresh install starts nothing until hpc setup.
systemctl try-restart hyperplane-client.service
if [ -e /etc/systemd/system/hyperplane-client.service ]; then
    echo "An install.sh installation is still active. To move it to this package (settings and pairing are kept):"
    echo "    sudo /usr/bin/hpc setup"
elif [ ! -e /etc/hyperplane-client/env ]; then
    echo "Next: sudo hpc setup https://hyperplane.example.com"
fi
exit 0
