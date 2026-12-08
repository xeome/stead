#!/bin/bash
R=${STEAD_ROOT:-}
journalctl -b -u greenboot-healthcheck.service -n 15 --no-pager 2>&1 |
	"$R/usr/libexec/stead/alert" red "$(uname -n): boot failed its health checks"
