#!/bin/sh
# Runs after the .deb is installed or upgraded: gives AppArmor Theseus's profile
# and has it loaded now, not at the next start of the computer. Without it
# Theseus does not start on Ubuntu 24.04 and later (see apparmor-theseus-desktop).
# An AppArmor that does not know the profile's rules (before 4.0) does not have
# the restriction either, and would fail on the file each time it starts.
profile=/etc/apparmor.d/theseus-desktop
if [ "$1" = configure ] && [ -e /etc/apparmor.d/abi/4.0 ]; then
  cp /opt/theseus/apparmor-profile "$profile"
  if aa-enabled --quiet 2>/dev/null; then
    apparmor_parser -r -T -W "$profile" || true
  fi
fi
exit 0
