#!/bin/bash
set -euo pipefail
R=${STEAD_ROOT:-}
"$R/usr/libexec/stead/settled" && exit 0
list=$R/var/lib/stead/bad-digests

digest=$(bootc status --format=json | python3 -c '
import json, sys
print(json.load(sys.stdin)["status"]["booted"]["image"]["imageDigest"])')
echo "$digest" >>"$list"
