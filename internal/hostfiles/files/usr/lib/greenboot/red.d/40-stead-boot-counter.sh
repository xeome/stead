#!/bin/sh
# GRUB cannot save its environment on btrfs, so with /boot on btrfs it never
# counts boot_counter down and greenboot reboots a red image forever.
# greenboot reads the counter after the red scripts, so count down here.
# Delete this once the fix for greenboot-rs/issues/262 is on every installed
# host. It may be in grub.cfg, which a package update does not replace.
# Only the path /boot/grub2/grubenv makes grub2-editenv use the btrfs block.
[ "$(stat -f -c %T /boot)" = btrfs ] || exit 0
# This read also mounts an automatic /boot, which the remount needs.
n=$(grub2-editenv /boot/grub2/grubenv list | sed -n 's/^boot_counter=//p' | head -n1)
case $n in ''|*[!0-9]*|0) exit 0 ;; esac
# The unit has PrivateMounts=yes, so /boot stays read-only for everything else.
mount -o remount,rw /boot && grub2-editenv /boot/grub2/grubenv set boot_counter=$((n - 1))
