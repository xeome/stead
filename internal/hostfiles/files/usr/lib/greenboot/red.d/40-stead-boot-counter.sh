#!/bin/sh
# GRUB cannot save its environment on btrfs, so with /boot on btrfs it never
# counts boot_counter down and greenboot reboots a red image forever.
# greenboot reads the counter after the red scripts, so count down here.
# Only the path /boot/grub2/grubenv makes grub2-editenv use the btrfs block.
[ "$(stat -f -c %T /boot)" = btrfs ] || exit 0
n=$(grub2-editenv /boot/grub2/grubenv list | sed -n 's/^boot_counter=//p' | head -n1)
case $n in ''|*[!0-9]*|0) exit 0 ;; esac
grub2-editenv /boot/grub2/grubenv set boot_counter=$((n - 1))
