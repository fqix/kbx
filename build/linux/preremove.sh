#!/bin/sh
# Runs before the .deb or .rpm is removed: takes along the background service of
# the cluster network, which Theseus installs when the user asks for it.
# dpkg passes "remove" or "upgrade", rpm how many versions will be left.
case "$1" in
  remove | 0)
    if [ -e /etc/systemd/system/theseus-tun.service ]; then
      /opt/theseus/theseus-tun uninstall || true
    fi
    ;;
esac
exit 0
