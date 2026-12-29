package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/xeome/stead/internal/repo"
)

func push(fs *flag.FlagSet, args []string) error {
	_ = fs.Parse(args)
	r, ok := load(".", ".")
	if !ok {
		return errReported
	}
	hosts, err := pushHosts(r, fs.Args())
	if err != nil {
		return err
	}
	branch, tip, err := releaseTip()
	if err != nil {
		return err
	}
	return pushTo(r, hosts, branch, tip)
}

func pushHosts(r *repo.Repo, args []string) ([]string, error) {
	all := slices.Sorted(maps.Keys(r.Hosts))
	if len(args) == 0 {
		return all, nil
	}
	img := args[0]
	if r.Images[img] == nil {
		return nil, fmt.Errorf("no image named %s", img)
	}
	if len(args) == 1 {
		hosts := slices.DeleteFunc(all, func(h string) bool { return r.Hosts[h].Image != img })
		if len(hosts) == 0 {
			return nil, fmt.Errorf("image %s has no hosts", img)
		}
		return hosts, nil
	}
	for _, h := range args[1:] {
		if r.Hosts[h] == nil || r.Hosts[h].Image != img {
			return nil, fmt.Errorf("image %s has no host named %s", img, h)
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(args[1:]))), nil
}

func pushTo(r *repo.Repo, hosts []string, branch, tip string) error {
	var err error
	for _, h := range hosts {
		digest, why := pushHost(h, r.Images[r.Hosts[h].Image].Address+":"+h, branch, tip)
		if why != "" {
			fmt.Fprintf(os.Stderr, "stead: %s: not pushed: %s\n", h, why)
			err = errReported
			continue
		}
		fmt.Println(h, digest)
	}
	return err
}

// releaseTip reads release_branch from stead.yml at the tip of origin's default branch,
// never in the checkout, so that a branch cannot name itself the release branch.
func releaseTip() (branch, tip string, err error) {
	out, err := exec.Command("git", "ls-remote", "--symref", "origin", "HEAD").Output()
	if err != nil {
		return "", "", fmt.Errorf("git ls-remote --symref origin HEAD: %w", err)
	}
	var def string
	for _, l := range strings.Split(string(out), "\n") {
		if ref, ok := strings.CutPrefix(l, "ref: refs/heads/"); ok {
			def, _, _ = strings.Cut(ref, "\t")
			break
		}
	}
	if def == "" {
		return "", "", errors.New("origin's HEAD names no branch; point it at the release branch (for a bare repo, git symbolic-ref HEAD refs/heads/<branch>; on a forge, its default-branch setting)")
	}
	tip, err = fetchTip(def, "refs/stead/default")
	if err != nil {
		return "", "", err
	}
	var rel string
	// The ./ makes the path relative to the stead repo, which can be a folder of the git repo.
	if y, err := exec.Command("git", "show", tip+":./stead.yml").Output(); err == nil {
		if rel, err = repo.ReleaseBranch(y); err != nil {
			return "", "", fmt.Errorf("stead.yml at the tip of %s on origin: %w", def, err)
		}
	}
	if rel == "" || rel == def {
		return def, tip, nil
	}
	tip, err = fetchTip(rel, "refs/stead/release")
	return rel, tip, err
}

// The full refspec keeps a tag named like the branch from taking its place.
func fetchTip(branch, ref string) (string, error) {
	fetch := exec.Command("git", "fetch", "-q", "origin", "--", "+refs/heads/"+branch+":"+ref)
	fetch.Stdout, fetch.Stderr = os.Stderr, os.Stderr
	if err := fetch.Run(); err != nil {
		return "", fmt.Errorf("git fetch origin %s: %w", branch, err)
	}
	tip, err := exec.Command("git", "rev-parse", "--verify", ref+"^{commit}").Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse %s: %w", ref, err)
	}
	return strings.TrimSpace(string(tip)), nil
}

func pushHost(host, tag, branch, tip string) (digest, why string) {
	inspect := exec.Command("podman", "image", "inspect", tag)
	inspect.Stderr = os.Stderr
	out, err := inspect.Output()
	if err != nil {
		return "", "no image " + tag + ": stead build makes it"
	}
	var imgs []struct {
		ID     string `json:"Id"`
		Labels map[string]string
	}
	if err := json.Unmarshal(out, &imgs); err != nil || len(imgs) != 1 {
		return "", fmt.Sprintf("podman image inspect %s: want one image, got %q", tag, out)
	}
	img := imgs[0]
	test := testHost(tip, host)
	revision := img.Labels["org.opencontainers.image.revision"]
	switch {
	case revision == "":
		return "", "the image has no revision label, because it was built from a git tree with changes"
	case test:
	case img.Labels["stead.cli.modified"] == "true":
		return "", "the stead CLI that built it was built from a checkout with uncommitted changes or untracked files"
	case img.Labels["stead.cli.modified"] != "false":
		return "", "the image has no stead.cli.modified=\"false\" label, so the stead CLI that built it may have had uncommitted changes or untracked files"
	default:
		if why := differsFromTip(revision, tip, branch); why != "" {
			return "", why
		}
	}
	f, err := os.CreateTemp("", "stead-digest")
	if err != nil {
		return "", err.Error()
	}
	f.Close()
	defer os.Remove(f.Name())
	push := exec.Command("podman", "push", "--digestfile", f.Name(), img.ID, tag)
	push.Stdout, push.Stderr = os.Stderr, os.Stderr // stdout is for stead's report
	if err := push.Run(); err != nil {
		return "", "podman push: " + err.Error()
	}
	b, err := os.ReadFile(f.Name())
	if err != nil {
		return "", err.Error()
	}
	return strings.TrimSpace(string(b)), ""
}

// --end-of-options keeps a label that starts with - from being an option.
func differsFromTip(rev, tip, branch string) string {
	err := exec.Command("git", "diff", "--quiet", "--end-of-options", rev, tip, "--", ".").Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return "the stead folder differs from the tip of " + branch
	}
	return "the label commit " + rev + " is not in this repo; fetch it, or build again from the tip"
}

// testHost reads test_host from host.yml at the tip of the release branch, never in the
// checkout, so that a branch cannot make its own host a test host. The ./ makes the path
// relative to the stead repo, which can be a folder of the git repo.
func testHost(tip, host string) bool {
	out, err := exec.Command("git", "show", tip+":./hosts/"+host+"/host.yml").Output()
	if err != nil {
		return false
	}
	return repo.TestHost(out)
}

func install(fs *flag.FlagSet, args []string) error {
	skipPush := fs.Bool("skip-push", false, "only print the steps, for an image that is already pushed")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return errUsage
	}
	host := fs.Arg(0)
	branch, tip, err := releaseTip()
	if err != nil {
		return err
	}
	// Refuse before the build, which takes minutes, what push would refuse after it.
	if !testHost(tip, host) {
		if why := differsFromTip("HEAD", tip, branch); why != "" {
			return fmt.Errorf("%s: not installed: %s", host, why)
		}
	}
	var r *repo.Repo
	if *skipPush {
		r, err = loadCommitted(host)
	} else if r, err = buildImages(nil, host); err == nil {
		err = pushTo(r, []string{host}, branch, tip)
	}
	if err != nil {
		return err
	}
	fmt.Printf("Run these steps as root on the machine that becomes %s:\n", host)
	for i, s := range installSteps(r, host) {
		fmt.Printf("%d. %s\n", i+1, s.text)
		if s.command != "" {
			fmt.Println("    " + strings.ReplaceAll(s.command, "\n", "\n    "))
		}
	}
	return nil
}

func loadCommitted(host string) (*repo.Repo, error) {
	git := exec.Command("git", "status", "--porcelain", "--", ".")
	git.Stderr = os.Stderr
	status, err := git.Output()
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	// The steps come from the files in this folder, but the pushed image comes from a commit.
	if len(status) > 0 {
		return nil, fmt.Errorf("%s: not installed: the stead folder has uncommitted changes or untracked files", host)
	}
	r, ok := load(".", ".")
	if !ok {
		return nil, errReported
	}
	if r.Hosts[host] == nil {
		return nil, fmt.Errorf("no host named %s", host)
	}
	return r, nil
}

// The last step is advice and has none.
type installStep struct{ text, command string }

// The reboot is the last command.
func installSteps(r *repo.Repo, host string) []installStep {
	h := r.Hosts[host]
	img := r.Images[h.Image]
	ref := img.Address + ":" + host
	var steps []installStep
	authfile, reboot := "", installStep{"Reboot:", "reboot"}
	if !img.Public {
		registry, _ := repo.Registry(img.Address)
		authfile = " --authfile /etc/ostree/auth.json"
		steps = append(steps, installStep{"Log in to the registry. podman asks for the username and the password. bootc reads the login from this file for the app images:",
			"podman login --authfile /etc/ostree/auth.json " + registry})
		reboot = installStep{"Remove the registry login from the old system, then reboot:", "rm -f /etc/ostree/auth.json && reboot"}
	}
	// The secrets are encrypted to ssh_host_key and step 3 keeps this machine's key, so another key boots a host that cannot read its secrets.
	unless, check := "", "if"
	if h.SSHHostKey != "" {
		unless = "this machine's SSH host key is ssh_host_key and "
		check = "if ! grep -qF '" + h.SSHHostKey + "' /etc/ssh/ssh_host_ed25519_key.pub; then\n" +
			"  echo \"stopped: this machine's SSH host key is not ssh_host_key in hosts/" + host + "/host.yml; run ssh-keyscan -t ed25519 <address> and put its key there, then run stead build and stead install again\"; false\n" +
			"elif"
	}
	// --network=host: Docker's firewall rule cuts off podman's own network, and
	// bootc pulls the app images only after it has emptied /boot.
	return append(steps,
		installStep{"Install " + ref + " over the running system. The install empties /boot and cannot be retried, and the new system has no other login than root's SSH keys. So it stops when /boot is an on-demand mount or a FAT partition, and unless " + unless + "/root/.ssh/authorized_keys holds a key without command=:",
			check + " grep -Eq ' /boot (autofs|vfat) ' /proc/self/mounts; then\n" +
				"  echo \"stopped: /boot is an on-demand mount or a FAT partition, and the install can empty it and then fail. A FAT /boot cannot take this install. For any other, give /boot a line in /etc/fstab with neither x-systemd.automount nor noauto, reboot this machine, then run this step again\"; false\n" +
				"elif grep -Ev '^[[:space:]]*(#|$)' /root/.ssh/authorized_keys | grep -qv 'command='; then\n" +
				"  podman run --rm" + authfile + " --privileged --network=host --pid=host --security-opt label=type:unconfined_t -v /dev:/dev -v /var/lib/containers:/var/lib/containers -v /:/target " + ref +
				" bootc install to-existing-root --acknowledge-destructive --bound-images=pull --root-ssh-authorized-keys /target/root/.ssh/authorized_keys --target-imgref " + ref + "\n" +
				"else\n" +
				"  echo \"stopped: copy the keys of the user you log in as, then run this step again: install -D -m 600 ~<user>/.ssh/authorized_keys /root/.ssh/authorized_keys\"; false\n" +
				"fi"},
		installStep{"Copy this system's SSH host key into the new system, so that the host keeps the key that ssh_host_key holds:",
			"o=$(grep -l '[:/]" + strings.ReplaceAll(ref, ".", `\.`) + "$' /ostree/deploy/default/deploy/*.origin) && install -m 600 /etc/ssh/ssh_host_ed25519_key /etc/ssh/ssh_host_ed25519_key.pub \"${o%.origin}/etc/ssh/\""},
		reboot,
		installStep{text: "After the reboot, log in as root@" + h.Hostname + ".\n" +
			"If bootloader-update.service failed, because the disk has an EFI partition the host does not boot from, mask it:\n" +
			"    systemctl mask bootloader-update.service"})
}
