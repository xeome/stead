package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/xeome/stead/internal/build"
	"github.com/xeome/stead/internal/hostfiles"
	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
)

func buildCmd(fs *flag.FlagSet, args []string) error {
	_ = fs.Parse(args)
	_, err := buildImages(fs.Args(), "")
	return err
}

func buildImages(names []string, only string) (*repo.Repo, error) {
	// SIGPIPE, because a ^C also ends a tee that reads the output. To catch a signal that nohup ignores would undo nohup.
	stops := slices.DeleteFunc([]os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE}, signal.Ignored)
	ctx, stop := signal.NotifyContext(context.Background(), stops...)
	defer stop()
	tmp, err := os.MkdirTemp("", "stead-build")
	if err != nil {
		return nil, err
	}
	// Nothing else ends a write to a pipe or a terminal whose reader pauses. No program runs by then, because terminate kills
	// it after 5 seconds.
	disarm := context.AfterFunc(ctx, func() {
		time.Sleep(10 * time.Second)
		os.RemoveAll(tmp)
		os.Exit(1)
	})
	r, err := buildAll(ctx, tmp, names, only)
	os.RemoveAll(tmp)
	// Not ctx.Err(): the deferred stop ends ctx too, and an armed exit would then end the push of stead install.
	if !disarm() {
		fmt.Fprintln(os.Stderr, "stead: the build stopped:", context.Cause(ctx)) // here, while a closed stderr cannot end stead
		return nil, errReported
	}
	return r, err
}

func buildAll(ctx context.Context, tmp string, names []string, only string) (*repo.Repo, error) {
	const dir = "."
	src, revision, err := source(ctx, tmp, dir)
	if err != nil {
		return nil, err
	}
	r, ok := load(src, dir)
	if !ok {
		return nil, errReported
	}
	if only != "" {
		if r.Hosts[only] == nil {
			return nil, fmt.Errorf("no host named %s", only)
		}
		names = []string{r.Hosts[only].Image}
	}
	if len(names) == 0 {
		names = slices.Sorted(maps.Keys(r.Images))
	}
	for _, n := range names {
		if r.Images[n] == nil {
			return nil, fmt.Errorf("no image named %s", n)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if _, err := exec.LookPath("skopeo"); err != nil {
		return nil, errors.New("skopeo is not on PATH, and stead build pins the app images with it")
	}
	cmd := program(ctx, "podman", "version", "--format", "{{.Client.Version}}")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("podman version: %w", err)
	}
	if v := strings.TrimSpace(string(out)); podmanTooOld(v) {
		return nil, fmt.Errorf("podman %s is too old; stead needs podman 5.1.0 or newer", v)
	}
	if only != "" {
		addr := r.Images[r.Hosts[only].Image].Address
		// Refuse before the build, which takes minutes, what the push would refuse after it. With no input, podman login only
		// tries the stored login at the registry; --get-login would also accept a wrong password.
		// It cannot try a stored identity token and fails with this text, but the push can use one, so the push judges it.
		if out, err := program(ctx, "podman", "login", addr).CombinedOutput(); err != nil && !strings.Contains(string(out), "auth file contains an Identity token") && !interrupted(ctx) {
			registry, _ := repo.Registry(addr)
			return nil, fmt.Errorf("%s: not installed: podman has no login that %s accepts; run podman login %s", only, registry, registry)
		}
	}
	l := build.Labels{Revision: revision}
	l.CLIRevision, l.CLIModified = cliBuild()
	err = nil
	for _, n := range names {
		if ctx.Err() != nil {
			break
		}
		if !buildImage(ctx, tmp, r, n, l, src, dir, only) {
			err = errReported
		}
	}
	return r, err
}

// podmanTooOld reports a podman before 5.1.0, whose heredoc parser blanks every shell variable that is not an ARG or ENV in an unquoted RUN <<EOF.
func podmanTooOld(v string) bool {
	v, _, _ = strings.Cut(v, "-")
	var n [3]int
	for i, f := range strings.SplitN(v, ".", 3) {
		n[i], _ = strconv.Atoi(f)
	}
	return slices.Compare(n[:], []int{5, 1, 0}) < 0
}

func source(ctx context.Context, tmp, dir string) (src, revision string, err error) {
	git := func(args ...string) *exec.Cmd { return program(ctx, "git", append([]string{"-C", dir}, args...)...) }
	status, err := git("status", "--porcelain", "--", ".").Output()
	switch {
	case err != nil:
		why := err.Error()
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.Exited() && len(exit.Stderr) > 0 {
			why = strings.TrimSuffix(string(exit.Stderr), "\n")
		} else if interrupted(ctx) {
			return "", "", err
		}
		fmt.Fprintln(os.Stderr, why)
		fmt.Fprintln(os.Stderr, "stead: git cannot read this folder: building the working tree, so the images carry no revision and stead push refuses them")
		return dir, "", nil
	case len(status) > 0:
		fmt.Fprintln(os.Stderr, "stead: not a clean git tree: building the working tree, so the images carry no revision and stead push refuses them")
		return dir, "", nil
	}
	head, err := git("rev-parse", "HEAD").Output()
	if err != nil {
		return "", "", fmt.Errorf("git rev-parse HEAD: %w", err)
	}
	src = filepath.Join(tmp, "source")
	if err := os.Mkdir(src, 0o755); err != nil {
		return "", "", err
	}
	archive, untar := git("archive", "HEAD"), program(ctx, "tar", "-x", "-C", src)
	pr, err := archive.StdoutPipe()
	if err != nil {
		return "", "", err
	}
	untar.Stdin = pr
	archive.Stderr, untar.Stderr = os.Stderr, os.Stderr
	if err = untar.Start(); err == nil {
		pr.Close() // tar holds its own copy; ours would keep git archive blocked on a full pipe after tar exits
		err = archive.Run()
		if werr := untar.Wait(); err == nil {
			err = werr
		}
	}
	if err != nil {
		return "", "", fmt.Errorf("git archive HEAD: %w", err)
	}
	return src, strings.TrimSpace(string(head)), nil
}

// program stays in stead's process group, so that ^\, ^Z and access to the terminal work as for stead.
func program(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	terminate(cmd)
	return cmd
}

func terminate(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		// Set earlier, it would also fail a command that ended well while the
		// reader of stead's stderr pauses.
		cmd.WaitDelay = 5 * time.Second
		return cmd.Process.Signal(syscall.SIGTERM)
	}
}

// A ^C ends the program too, and stead can see that end before the signal.
func interrupted(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(time.Second):
		return false
	}
}

func podman(ctx context.Context, args ...string) error {
	cmd := program(ctx, "podman", args...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr // stdout is for stead's report
	err := cmd.Run()
	if err != nil && interrupted(ctx) {
		return context.Cause(ctx)
	}
	return err
}

func image(ctx context.Context, tmp, tag, pull string, write func(dir string) ([]hostfiles.Unit, error)) (id string, units []hostfiles.Unit, err error) {
	work, err := os.MkdirTemp(tmp, "image")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(work) // not only with tmp, so that the images of a build never fill $TMPDIR together
	dir, iid := filepath.Join(work, "context"), filepath.Join(work, "iid")
	if err := os.Mkdir(dir, 0o755); err != nil {
		return "", nil, err
	}
	if units, err = write(dir); err != nil {
		return "", nil, err
	}
	if err := podman(ctx, "build", pull, "--tag="+tag, "--iidfile="+iid, dir); err != nil {
		return "", nil, fmt.Errorf("podman build: %w", err)
	}
	b, err := os.ReadFile(iid)
	return strings.TrimSpace(string(b)), units, err
}

func printUnits(who string, units []hostfiles.Unit) {
	for _, u := range units {
		state := "off"
		if u.On {
			state = "on"
		}
		fmt.Printf("%s: %s %s: %s\n", who, u.Name, state, u.Reason)
	}
}

func buildImage(ctx context.Context, tmp string, r *repo.Repo, name string, l build.Labels, src, dir, only string) bool {
	img := r.Images[name]
	var hosts, tags []string
	for _, h := range slices.Sorted(maps.Keys(r.Hosts)) {
		if r.Hosts[h].Image == name {
			hosts, tags = append(hosts, h), append(tags, img.Address+":"+h)
		}
	}
	// Before anything can fail, so that a host that gets no new image keeps no image of an earlier build.
	if len(tags) > 0 {
		if err := podman(ctx, append([]string{"rmi", "--ignore"}, tags...)...); err != nil {
			fmt.Fprintf(os.Stderr, "stead: image %s: podman rmi: %v\n", name, err)
			return false
		}
	}
	levels, fails := render.Image(r, name, func(ref string) (string, error) {
		return build.PinWith(func(name string, args ...string) *exec.Cmd { return program(ctx, name, args...) }, ref)
	})
	if len(fails) > 0 && interrupted(ctx) || !report(fails, src, dir) {
		return false
	}
	tag := "localhost/stead/" + name + ":shared"
	id, units, err := image(ctx, tmp, tag, "--pull=newer", func(dir string) ([]hostfiles.Unit, error) {
		return build.Shared(dir, img, levels, l)
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "stead: image %s: %v; its hosts are not built: %s\n", name, err, strings.Join(hosts, " "))
		return false
	}
	printUnits(name, units)
	for _, p := range img.Plugins {
		printUnits(name, []hostfiles.Unit{{Name: p.Name, On: p.On, Reason: p.Reason}})
	}
	fmt.Println(name+":", tag, id)
	ok := true
	for i, h := range hosts {
		if only != "" && h != only {
			continue
		}
		if ctx.Err() != nil {
			return false
		}
		tree, fails := render.Host(r, h)
		if !report(fails, src, dir) {
			fmt.Fprintf(os.Stderr, "stead: host %s: its files fail the check\n", h)
			ok = false
			continue
		}
		hid, units, err := image(ctx, tmp, tags[i], "--pull=never", func(dir string) ([]hostfiles.Unit, error) {
			return build.Host(dir, id, img, tree, l)
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "stead: host %s: %v\n", h, err)
			ok = false
			continue
		}
		printUnits(h, units)
		fmt.Println(h+":", tags[i], hid)
	}
	return ok
}
