// Package secrets runs sops on a host's secret files with a config that stead
// makes for each call, so the repo holds no .sops.yaml.
package secrets

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

var ErrNoSops = errors.New("sops: not found in PATH")

func Edit(recipients []string, file string) error {
	return run(recipients, os.Stdout, os.Stderr, "edit", "--input-type", "dotenv", "--output-type", "dotenv", file)
}

func UpdateKeys(recipients []string, file string, out io.Writer) error {
	return run(recipients, out, out, "updatekeys", "-y", "--input-type", "dotenv", file)
}

// A recipient in remove is as the file stores it.
func Rotate(recipients, remove, add []string, file string, out io.Writer) error {
	args := []string{"rotate", "-i", "--input-type", "dotenv", "--output-type", "dotenv"}
	if len(remove) > 0 {
		args = append(args, "--rm-age", strings.Join(remove, ","))
	}
	if len(add) > 0 {
		args = append(args, "--add-age", strings.Join(add, ","))
	}
	return run(recipients, out, out, append(args, file)...)
}

// The config has no path_regex, because sops matches it against the path
// relative to the config, which is outside the repo.
func run(recipients []string, stdout, stderr io.Writer, args ...string) error {
	if _, err := exec.LookPath("sops"); err != nil {
		return ErrNoSops
	}
	f, err := os.CreateTemp("", "stead-sops-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = fmt.Fprintf(f, "creation_rules:\n  - age: %q\n", strings.Join(recipients, ","))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	cmd := exec.Command("sops", append([]string{"--config", f.Name()}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	return cmd.Run()
}
