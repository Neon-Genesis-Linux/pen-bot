package main

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func TestMissingTokenExitsUnsuccessfully(t *testing.T) {
	if os.Getenv("PEN_TEST_MISSING_TOKEN") == "1" {
		t.Setenv("BOT_TOKEN", "")
		main()
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestMissingTokenExitsUnsuccessfully$")
	cmd.Env = append(os.Environ(), "PEN_TEST_MISSING_TOKEN=1")
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("missing token: got %v, want exit status 1: %s", err, output)
	}
}
