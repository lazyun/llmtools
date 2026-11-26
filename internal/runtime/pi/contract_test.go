package pi

import (
	"ai-worker-mcp/internal/agent"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHealthProbeNeverAsksForAGeneration proves the passive-health freeze: the
// handshake may start Pi and speak its protocol, but it must never send a
// prompt, select a model or reach a provider.
func TestHealthProbeNeverAsksForAGeneration(t *testing.T) {
	r := fakeRuntimeSetup(t)
	dir := t.TempDir()
	commands, argv := filepath.Join(dir, "commands.jsonl"), filepath.Join(dir, "argv.txt")
	t.Setenv("FAKE_PI_LOG", commands)
	t.Setenv("FAKE_PI_ARGV", argv)
	if _, e := r.adapter.Health(context.Background()); e != nil {
		t.Fatal(e)
	}
	sent, e := os.ReadFile(commands)
	if e != nil {
		t.Fatal(e)
	}
	for _, command := range []string{"get_state", "get_commands", "get_last_assistant_text", "abort"} {
		if !strings.Contains(string(sent), `"type":"`+command+`"`) {
			t.Fatalf("health completed without %s: %s", command, sent)
		}
	}
	started, e := os.ReadFile(argv)
	if e != nil {
		t.Fatal(e)
	}
	// --offline is what makes "no provider traffic" a property of the launch
	// rather than a promise about the command list.
	for _, want := range []string{"--offline", "--no-session", "--tools", "--no-builtin-tools"} {
		if !strings.Contains(string(started), "\n"+want+"\n") {
			t.Fatalf("health probe launched without %s: %s", want, started)
		}
	}
	for _, forbidden := range []string{"--provider", "--model", "--api-key", `"type":"prompt"`} {
		if strings.Contains(string(started)+string(sent), forbidden) {
			t.Fatalf("health asked the runtime to select or serve a model (%s): %s / %s", forbidden, started, sent)
		}
	}
}

func TestPiAcceptsCapabilitiesWithoutAVersion(t *testing.T) {
	for _, tc := range []struct {
		name   string
		noMCP  string
		noFlag int
	}{
		{name: "legacy CLI", noFlag: 0},
		{name: "CLI with MCP toggle", noMCP: "1", noFlag: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := fakeRuntimeSetup(t)
			argv := filepath.Join(t.TempDir(), "argv.txt")
			t.Setenv("FAKE_PI_ARGV", argv)
			t.Setenv("FAKE_PI_NO_MCP", tc.noMCP)
			t.Setenv("FAKE_PI_NO_VERSION", "1")
			t.Setenv("FAKE_PI_TEXT", "done")
			ctx := context.Background()
			health, err := r.adapter.Health(ctx)
			if err != nil || !health.Healthy || health.Version != "" {
				t.Fatalf("health = %+v, %v", health, err)
			}
			task := agent.AgentTask{Agent: "research", Objective: "test task"}
			handle, err := r.adapter.StartTask(ctx, task, "research", "openai/gpt-5-mini")
			if err != nil {
				t.Fatal(err)
			}
			for range 2 { // The second turn restores the session in a new process.
				if result, err := r.adapter.ContinueTask(ctx, handle, task, nil); err != nil || result.Content != "done" {
					t.Fatalf("task = %+v, %v", result, err)
				}
			}
			args, err := os.ReadFile(argv)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Count(string(args), "\n--no-mcp\n"); got != tc.noFlag {
				t.Fatalf("--no-mcp passed %d times, want %d: %s", got, tc.noFlag, args)
			}
		})
	}
}

func TestPiRejectsMissingRequiredCapabilities(t *testing.T) {
	for _, tc := range []struct{ env, value string }{
		{"FAKE_PI_MISSING_FLAG", "1"},
		{"FAKE_PI_UNSUPPORTED_RPC", "get_commands"},
		{"FAKE_PI_UNSUPPORTED_RPC", "get_last_assistant_text"},
		{"FAKE_PI_UNSUPPORTED_RPC", "abort"},
	} {
		t.Run(tc.env+"="+tc.value, func(t *testing.T) {
			r := fakeRuntimeSetup(t)
			t.Setenv(tc.env, tc.value)
			t.Setenv("FAKE_PI_VERSION", "99.0.0")
			if _, err := r.adapter.Health(context.Background()); codeOf(t, err) != "RUNTIME_PROTOCOL_ERROR" {
				t.Fatalf("incompatible Pi was accepted: %v", err)
			}
		})
	}
}

func TestPiRefusesUnexpectedToolsBeforeDispatch(t *testing.T) {
	r := fakeRuntimeSetup(t)
	log := filepath.Join(t.TempDir(), "commands.jsonl")
	t.Setenv("FAKE_PI_LOG", log)
	t.Setenv("FAKE_PI_TASK_EXTRA_TOOL", "mcp__unexpected__tool")
	ctx := context.Background()
	task := agent.AgentTask{Agent: "research", Objective: "test task"}
	if _, err := r.adapter.StartTask(ctx, task, "research", "openai/gpt-5-mini"); codeOf(t, err) != "RUNTIME_PROTOCOL_ERROR" {
		t.Fatalf("new session with unexpected tool was accepted: %v", err)
	}
	if _, err := r.adapter.ContinueTask(ctx, readHandle(), task, nil); codeOf(t, err) != "RUNTIME_PROTOCOL_ERROR" {
		t.Fatalf("restored session with unexpected tool was accepted: %v", err)
	}
	sent, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sent), `"type":"prompt"`) {
		t.Fatalf("a task was dispatched with unexpected tools: %s", sent)
	}
}
