#!/bin/sh
# Legacy: install.sh is retired. hyperplane-client now ships as .deb and .rpm
# packages. This file only stays so old instructions print the new ones.
cat >&2 <<'EOF'
install.sh is retired. Install the hyperplane-client package instead:
https://github.com/subtype-space/hyperplane-client#install

An existing install.sh installation keeps running. To move it to the
package, install the package and run: sudo /usr/bin/hpc setup
EOF
exit 1
