#!/bin/sh
# Removal keeps the settings and pairing, so a reinstall and hpc setup pick
# them up again. Only deb purge deletes them (rpm has no purge).
if [ "$1" = purge ]; then
    rm -f /etc/hyperplane-client/env /etc/systemd/system/hyperplane-client.service.d/setup.conf
    rmdir /etc/hyperplane-client /etc/systemd/system/hyperplane-client.service.d 2>/dev/null
    rm -rf /var/lib/private/hyperplane-client /var/lib/hyperplane-client
fi
command -v systemctl >/dev/null && systemctl daemon-reload
exit 0
