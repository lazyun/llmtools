package pi

import (
	"ai-worker-mcp/internal/agent"
	"context"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

type runtimeCapabilities struct {
	binary  string
	version string
	noMCP   bool
}

func (c runtimeCapabilities) appendFlags(args []string) []string {
	if c.noMCP {
		return append(args, "--no-mcp")
	}
	return args
}

var isolationFlags = []string{
	"--no-builtin-tools", "--no-extensions", "--no-context-files", "--no-skills",
	"--no-prompt-templates", "--no-themes", "--no-approve",
}

var helpOption = regexp.MustCompile(`(?m)^[ \t]*(?:-[a-zA-Z]+,?[ \t]+)?(--[a-z][a-z0-9-]*)(?:[ \t,=]|$)`)

func (a *Adapter) checkRuntime(ctx context.Context, l launch) (runtimeCapabilities, error) {
	a.mu.Lock()
	caps, checked := a.caps, a.healthAt
	a.mu.Unlock()
	if caps.binary == l.binary && time.Since(checked) < healthTTL {
		return caps, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	caps, err := probeCLI(ctx, l.binary)
	if err != nil {
		return runtimeCapabilities{}, err
	}
	if err := a.probeRPC(ctx, l, caps); err != nil {
		return runtimeCapabilities{}, err
	}
	a.mu.Lock()
	a.caps, a.healthAt = caps, time.Now()
	a.mu.Unlock()
	return caps, nil
}

func probeCLI(ctx context.Context, binary string) (runtimeCapabilities, error) {
	// Some Pi releases initialize project trust even for --help. Use an empty
	// working and configuration directory so inspecting flags starts no resources.
	dir, err := os.MkdirTemp("", "llmtools-pi-cli-")
	if err != nil {
		return runtimeCapabilities{}, agent.E("RUNTIME_UNAVAILABLE")
	}
	defer os.RemoveAll(dir)
	env := commandEnvironment(ctx, binary, []string{"PI_CODING_AGENT_DIR=" + dir, "PI_OFFLINE=1", "NO_COLOR=1"})
	cmd, err := piCommand(ctx, binary, "--help")
	if err != nil {
		return runtimeCapabilities{}, agent.E("RUNTIME_NOT_FOUND")
	}
	cmd.Dir, cmd.Env = dir, env
	help, err := cmd.Output()
	if err != nil {
		return runtimeCapabilities{}, agent.E("RUNTIME_UNAVAILABLE")
	}
	flags := map[string]bool{}
	for _, option := range helpOption.FindAllSubmatch(help, -1) {
		flags[string(option[1])] = true
	}
	required := []string{
		"--mode", "--offline", "--no-session", "--extension", "--tools",
		"--session-dir", "--session", "--provider", "--model", "--list-models",
	}
	for _, flag := range append(required, isolationFlags...) {
		if !flags[flag] {
			return runtimeCapabilities{}, agent.E("RUNTIME_PROTOCOL_ERROR")
		}
	}
	caps := runtimeCapabilities{binary: binary, noMCP: flags["--no-mcp"]}
	// Version is display metadata. A working runtime can omit it.
	versionCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if cmd, err := piCommand(versionCtx, binary, "--version"); err == nil {
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.Output(); err == nil {
			caps.version = strings.TrimSpace(string(out))
		}
	}
	return caps, nil
}

func (a *Adapter) probeRPC(ctx context.Context, l launch, caps runtimeCapabilities) error {
	l.args = caps.appendFlags([]string{"--offline", "--no-session"})
	args := a.launchArgs(&l, "", false, "", "", "")
	p, err := startProcess(ctx, l, args)
	if err != nil {
		return err
	}
	defer p.kill()
	state, err := p.sessionState(ctx)
	if err != nil {
		return mapProcessError(p, err)
	}
	if state.SessionID == "" || state.SessionFile != "" || *state.IsStreaming {
		return agent.E("RUNTIME_PROTOCOL_ERROR")
	}
	if err := p.verifyTools(ctx, l.tools); err != nil {
		return err
	}
	if _, err := p.lastAssistantText(ctx); err != nil {
		return mapProcessError(p, err)
	}
	if _, err := p.request(ctx, "health-abort-"+shortID(), map[string]any{"type": "abort"}); err != nil {
		return mapProcessError(p, err)
	}
	return nil
}

// The bridge publishes Pi's active tools in its startup command metadata.
// Reading it needs no model or tool call.
func (p *process) verifyTools(ctx context.Context, expected []string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	data, err := p.request(ctx, "tools-"+shortID(), map[string]any{"type": "get_commands"})
	if err != nil {
		return mapProcessError(p, err)
	}
	var catalogue struct {
		Commands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Source      string `json:"source"`
		} `json:"commands"`
	}
	if json.Unmarshal(data, &catalogue) != nil {
		return agent.E("RUNTIME_PROTOCOL_ERROR")
	}
	for _, command := range catalogue.Commands {
		if command.Name == "llmtools-runtime-probe" && command.Source == "extension" {
			var active []string
			if json.Unmarshal([]byte(command.Description), &active) != nil {
				break
			}
			slices.Sort(active)
			if slices.Equal(active, slices.Sorted(slices.Values(expected))) {
				return nil
			}
		}
	}
	return agent.E("RUNTIME_PROTOCOL_ERROR")
}
