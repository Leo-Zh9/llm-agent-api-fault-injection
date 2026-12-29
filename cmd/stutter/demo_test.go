package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The first command a new user runs must leave the checkout clean.
func TestMakeDemoWritesOnlyIgnoredFiles(t *testing.T) {
	cmd := exec.Command("make", "-n", "demo", "GO=go")
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("make: %v %s", err, out)
	}
	ignored, err := os.ReadFile("../../.gitignore")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(line, "stutter bench") {
			continue
		}
		found = true
		f := strings.Fields(line)
		dir := ""
		for i, a := range f[:len(f)-1] {
			if a == "-out" {
				dir = f[i+1]
			}
		}
		if dir == "" || !strings.Contains("\n"+string(ignored), "\n"+dir+"/\n") {
			t.Fatalf("demo writes to %q, which git does not ignore: %s", dir, line)
		}
	}
	if !found {
		t.Fatalf("demo runs no benchmark:\n%s", out)
	}
}
