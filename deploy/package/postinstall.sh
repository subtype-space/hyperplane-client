#!/bin/sh
# deb: "configure" on install and upgrade. rpm: 1 on install, 2 on upgrade.
command -v systemctl >/dev/null || exit 0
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
