package pi

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// LookPath resolves Pi consistently for Desktop discovery and the adapter.
// The managed installer puts its launcher in ~/.local/bin, which GUI PATHs
// can omit. Explicit executable paths keep their ordinary lookup semantics.
func LookPath(binary string) (string, error) {
	found, err := exec.LookPath(binary)
	if err == nil {
		return filepath.Abs(found)
	}
	if binary == Kind && runtime.GOOS != "windows" {
		home, _ := os.UserHomeDir()
		for _, dir := range []string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin"} {
			if filepath.IsAbs(dir) {
				if found, candidateErr := exec.LookPath(filepath.Join(dir, Kind)); candidateErr == nil {
					return found, nil
				}
			}
		}
	}
	return "", err
}

// npm installs Pi beside its Node executable, while macOS GUI applications
// often inherit a PATH without that installation. Keep the configured shim's
// directory (not its symlink target) available to its shebang interpreter.
func commandEnvironment(ctx context.Context, binary string, overrides []string) []string {
	env := append(os.Environ(), overrides...)
	dir := filepath.Dir(binary)
	path := ""
	for i := len(env) - 1; i >= 0; i-- {
		key, value, ok := strings.Cut(env[i], "=")
		if ok && (key == "PATH" || runtime.GOOS == "windows" && strings.EqualFold(key, "PATH")) {
			path = value
			break
		}
	}
	entries := filepath.SplitList(path)
	found := false
	for _, entry := range entries {
		if entry == dir || runtime.GOOS == "windows" && strings.EqualFold(filepath.Clean(entry), filepath.Clean(dir)) {
			found = true
			break
		}
	}
	if !found {
		entries = append([]string{dir}, entries...)
	}
	if runtime.GOOS != "windows" && !hasNode(entries) {
		if fallback := nodeDirectory(ctx); fallback != "" {
			entries = append(entries, fallback)
		}
	}
	return append(env, "PATH="+strings.Join(entries, string(os.PathListSeparator)))
}

func hasNode(dirs []string) bool {
	for _, dir := range dirs {
		if filepath.IsAbs(dir) {
			if _, err := exec.LookPath(filepath.Join(dir, "node")); err == nil {
				return true
			}
		}
	}
	return false
}

func nodeDirectory(ctx context.Context) string {
	for _, dir := range []string{os.Getenv("NVM_BIN"), "/opt/homebrew/bin", "/usr/local/bin"} {
		if hasNode([]string{dir}) {
			return dir
		}
	}
	return nvmDefaultNodeDirectory(ctx)
}

func nvmDefaultNodeDirectory(ctx context.Context) string {
	nvmDir := os.Getenv("NVM_DIR")
	if nvmDir == "" {
		if configDir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(configDir) {
			nvmDir = filepath.Join(configDir, "nvm")
		} else if home, err := os.UserHomeDir(); err == nil {
			nvmDir = filepath.Join(home, ".nvm")
		}
	}
	if !filepath.IsAbs(nvmDir) {
		return ""
	}
	script := filepath.Join(nvmDir, "nvm.sh")
	if info, err := os.Stat(script); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// Ask the user's NVM installation to resolve its default alias without
	// loading login profiles or selecting a version from the working directory.
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `. "$1" --no-use && nvm which --silent default`, "sh", script)
	cmd.Dir = nvmDir
	cmd.Env = append(os.Environ(), "NVM_DIR="+nvmDir, "PATH=/usr/bin:/bin")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	node := strings.TrimSpace(string(out))
	if filepath.IsAbs(node) && filepath.Base(node) == "node" {
		if path, err := exec.LookPath(node); err == nil {
			return filepath.Dir(path)
		}
	}
	return ""
}
