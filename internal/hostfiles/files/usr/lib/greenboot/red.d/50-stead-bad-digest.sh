#!/bin/bash
set -euo pipefail
R=${STEAD_ROOT:-}
list=$R/var/lib/stead/bad-digests

digest=$(bootc status --format=json | python3 -c '
import json, sys
print(json.load(sys.stdin)["status"]["booted"]["image"]["imageDigest"])')
mkdir -p "${list%/*}"
echo "$digest" >>"$list"
