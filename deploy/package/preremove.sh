#!/bin/sh
# Stop on removal only, not on upgrade. deb: "remove". rpm: 0.
case "$1" in
    remove|0) systemctl disable --now hyperplane-client.service >/dev/null 2>&1 || true;;
esac
exit 0
