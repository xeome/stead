# stead-vm Specification

## Purpose
`stead vm run` boots the images of test hosts as local virtual machines, runs one command against them and removes them. It needs linux/amd64 with `/dev/kvm`, qemu, OVMF firmware, mtools, openssh and podman, and sops for a host whose image is not public. Not supported: an app image whose address starts with the host image's own address; a host image that turns off DHCP on network cards it does not know.

## Requirements
### Requirement: Run a command against test hosts
`stead vm run [--host-key <host>=<file>]... [--qemu-args <host>=<args>]... <host>... -- <command> [args...]` SHALL boot one VM per host, all at once, each installed from the image `<address>:<host>` in podman's storage by the steps `stead install` prints. It SHALL then run the command once, with its own stdin, stdout and stderr, and exit with the command's exit code, or 128+n when signal n ended the command.

#### Scenario: Command's exit code
- **WHEN** `web1-test` is a test host with an image, and the user runs `stead vm run web1-test -- sh -c 'exit 7'`
- **THEN** stead exits 7

### Requirement: Registry login in the VM
For a host whose image does not set `public: true`, stead SHALL write the login of the host's `registry` secret into the VM in place of the printed `podman login` step, and SHALL NOT test it. When the registry refuses the login, a pull of an app image from that registry fails the VM, also when the image is public.

#### Scenario: Registry login that is a placeholder
- **WHEN** `registry.env.sops` of `db1-test` holds a user and a token that `registry.example.com` does not accept, no app image of `db1-test` comes from there, and the user runs `stead vm run --host-key db1-test=db1-test.key db1-test -- true`
- **THEN** stead does not run `podman login`, the VM boots and stead exits 0

### Requirement: Output, builds and boot checks
Once the repo passes its checks, only the command SHALL write to stdout. stead SHALL NOT build an image and SHALL NOT wait for the host's boot check. `--qemu-args` is split at spaces and goes last on that VM's QEMU command line.

#### Scenario: Command ended by a signal
- **WHEN** the command is `sh -c 'echo out; kill -TERM $$'`
- **THEN** stead's stdout is exactly `out` and it exits 143

### Requirement: What the command gets
The command's environment SHALL hold `STEAD_VM_SSH_CONFIG`, an ssh config file in which each host's folder name reaches root on its VM and checks its host key, and `STEAD_VM_REGISTRY`, the address of the local registry, which takes pushes without a login over plain http. An image pushed there under the path of the host image's address and the host's tag SHALL be what that VM's next update installs.

#### Scenario: Environment of the command
- **WHEN** the command is `sh -c 'ssh -G -F "$STEAD_VM_SSH_CONFIG" web1-test'`
- **THEN** the output names user root, a port on 127.0.0.1 and strict host key checking, and the known hosts file it names holds the `ssh_host_key` of `web1-test`

### Requirement: Hosts that get no VM
stead SHALL start nothing and exit 1 when a host does not exist, a host's `host.yml` in the checkout does not set `test_host: true`, a host has no image in podman's storage, a host sets `ssh_host_key` and `--host-key` gives no key for it, or `--host-key` gives a key that is not the private half of the host's `ssh_host_key`. It SHALL print one line for each host it refuses.

#### Scenario: VM of a host that is not a test host
- **WHEN** `hosts/web1/host.yml` does not set `test_host: true`, and the user runs `stead vm run web1 -- true`
- **THEN** stead prints `stead: web1: no VM: hosts/web1/host.yml does not set test_host: true, and a VM runs the host's real apps with its real secrets` and exits 1

#### Scenario: VM of a host with no image
- **WHEN** podman's storage holds no `registry.example.com/stead/web:web1-test`, and the user runs `stead vm run web1-test -- true`
- **THEN** stead prints `stead: web1-test: no VM: no image registry.example.com/stead/web:web1-test: stead build makes it` and exits 1

#### Scenario: Host key that does not match
- **WHEN** the user gives `--host-key web1-test=other.key`, and `other.key` holds a key other than the private half of `ssh_host_key`
- **THEN** stead prints `stead: web1-test: no VM: other.key is not the private half of ssh_host_key in hosts/web1-test/host.yml` and exits 1

### Requirement: Runs that do not start
stead SHALL start nothing and exit 1 when the command is not found or the machine cannot run the VMs. A flag for a host that is not named, or a host or flag given twice, SHALL be a usage error with exit code 2.

#### Scenario: Host named twice
- **WHEN** the user runs `stead vm run web1-test web1-test -- true`
- **THEN** stead prints its usage and exits 2

### Requirement: Nothing left over
When the command ends, a VM fails to install or boot, or stead gets SIGINT, SIGTERM or SIGHUP, stead SHALL stop the VMs and the command, and remove the local registry and its files. After SIGINT, SIGTERM or SIGHUP it SHALL exit 1. A VM SHALL end when stead is killed.

#### Scenario: Cancelled run
- **WHEN** stead gets SIGHUP while a command that ignores SIGTERM runs
- **THEN** stead exits 1 and no command, QEMU process, registry container or file of the run is left, also when nothing reads its stderr any more

#### Scenario: Killed run
- **WHEN** stead gets SIGKILL while the command runs
- **THEN** no QEMU process of the run is left, and no file of the run holds the key given with `--host-key`

### Requirement: VM that fails
When a VM fails to install or boot, stead SHALL print the end of its console and exit 1 without running the command. A VM has failed when it ends before the command starts, when an install step fails, or when the stock system takes over 5 minutes to answer, the install step over 30 or the new system over 10.

#### Scenario: VM that fails to install
- **WHEN** the user names `web1-test` and `web2-test`, and the install step of `web2-test` fails
- **THEN** stead prints the end of that VM's console, exits 1 without running the command, and no QEMU process, registry container or file of the run is left for either host
