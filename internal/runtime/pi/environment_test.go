package pi

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Covers version detection, the RPC handshake and model discovery when Pi's
// interpreter is installed beside its shim but absent from the GUI PATH.
func TestPiLaunchFindsAdjacentInterpreterOutsidePATH(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("FAKE_PI_MODEL_TABLE", "provider model\nopenai gpt-5-mini\n")
	binary := fakePi(t)
	interpreter := filepath.Join(filepath.Dir(binary), "llmtools-pi-test-interpreter")
	if e := os.Symlink("/bin/sh", interpreter); e != nil {
		t.Fatal(e)
	}
	script := strings.Replace(fakePiScript, "#!/bin/sh", "#!/usr/bin/env llmtools-pi-test-interpreter", 1)
	if e := os.WriteFile(binary, []byte(script), 0o700); e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	adapter, e := New(Spec{Binary: binary, ControlDB: filepath.Join(dir, "db"), SessionDir: filepath.Join(dir, "sessions")})
	if e != nil {
		t.Fatal(e)
	}
	defer adapter.Close()
	if health, e := adapter.Health(context.Background()); e != nil || !health.Healthy {
		t.Fatalf("GUI health: %+v %v", health, e)
	}
	if models, e := adapter.ListModels(context.Background()); e != nil || len(models) != 1 || models[0].ID != "openai/gpt-5-mini" {
		t.Fatalf("GUI models: %+v %v", models, e)
	}
	if path := os.Getenv("PATH"); path != "/usr/bin:/bin" {
		t.Fatalf("parent PATH changed: %s", path)
	}
}

func TestPiLookupFindsManagedLauncherOutsidePATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("managed launcher uses a Unix installation path")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(home, "empty"))
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(dir, "pi")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := LookPath("pi"); err != nil || got != launcher {
		t.Fatalf("managed launcher: %q, %v", got, err)
	}
	if got, err := LookPath(filepath.Join(home, "old", "pi")); err == nil {
		t.Fatalf("missing explicit path resolved as %s", got)
	}
}

func TestNVMDefaultNodeDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("NVM uses a Unix shell")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("NVM_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	nvm := filepath.Join(home, ".nvm")
	bin := filepath.Join(nvm, "versions", "node", "v23.11.1", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	script := `nvm() {
  [ "$*" = "which --silent default" ] || return 1
  printf '%s\n' "$NVM_DIR/versions/node/v23.11.1/bin/node"
}`
	if err := os.WriteFile(filepath.Join(nvm, "nvm.sh"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := nvmDefaultNodeDirectory(context.Background()); got != bin {
		t.Fatalf("NVM default Node directory: %q, want %q", got, bin)
	}
}
