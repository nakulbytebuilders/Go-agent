package updater

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

// systemFixture is the Linux/macOS install: a root-owned agent binary that
// the system updater replaces, then restarts the agents.
func systemFixture(t *testing.T) (*fixture, *int) {
	f := newFixture(t)
	f.exe = filepath.Join(f.dir, "agent")
	if err := os.WriteFile(f.exe, []byte(oldBinary), 0o755); err != nil {
		t.Fatal(err)
	}
	f.updater.exePath = f.exe
	f.updater.goos = "linux"
	restarts := 0
	return f, &restarts
}

func TestSystemUpdateInstallsTheVerifiedBinaryAndRestartsTheAgents(t *testing.T) {
	f, restarts := systemFixture(t)

	if err := f.updater.systemUpdate(context.Background(), func() { *restarts++ }); err != nil {
		t.Fatalf("system update failed: %v", err)
	}

	if got := f.read(f.exe); got != newBinary {
		t.Fatalf("agent should be the new binary, got %q", got)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(f.exe); fi.Mode().Perm()&0o111 == 0 {
			t.Fatalf("the new agent must be executable, mode %v", fi.Mode())
		}
	}
	if f.exists(".agent.new") {
		t.Fatal("the download must not be left beside the agent")
	}
	if *restarts != 1 {
		t.Fatalf("expected the agents to be restarted once, got %d", *restarts)
	}
}

func TestSystemUpdateAsksForItsOwnPlatform(t *testing.T) {
	f, _ := systemFixture(t)
	f.offer.UpdateAvailable = false
	f.updater.goos, f.updater.goarch = "darwin", "arm64"

	if err := f.updater.systemUpdate(context.Background(), func() {}); err != nil {
		t.Fatal(err)
	}
	if f.query != "version=1.0.4&os=darwin&arch=arm64" {
		t.Fatalf("unexpected update check query %q", f.query)
	}
}

func TestSystemUpdateRefusesWhatFailsVerification(t *testing.T) {
	cases := map[string]func(f *fixture){
		"checksum mismatch": func(f *fixture) { f.served = "tampered binary" },
		"no checksum":       func(f *fixture) { f.offer.SHA256 = "" },
		"wrong version": func(f *fixture) {
			f.updater.probeVersion = func(context.Context, string) (string, error) { return "1.0.4", nil }
		},
		"not newer": func(f *fixture) { f.offer.LatestVersion = "1.0.4" },
		"download fails": func(f *fixture) {
			f.offer.DownloadURL = f.offer.DownloadURL[:len(f.offer.DownloadURL)-len("/download")] + "/missing"
		},
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			f, restarts := systemFixture(t)
			breakIt(f)

			_ = f.updater.systemUpdate(context.Background(), func() { *restarts++ })

			if got := f.read(f.exe); got != oldBinary {
				t.Fatalf("the agent must be untouched, got %q", got)
			}
			if f.exists(".agent.new") {
				t.Fatal("a refused download must not be left behind")
			}
			if *restarts != 0 {
				t.Fatal("nothing may be restarted")
			}
		})
	}
}

func TestSystemUpdateWithNothingNewerDoesNothing(t *testing.T) {
	f, restarts := systemFixture(t)
	f.offer.UpdateAvailable = false

	if err := f.updater.systemUpdate(context.Background(), func() { *restarts++ }); err != nil {
		t.Fatal(err)
	}
	if f.downloads.Load() != 0 || *restarts != 0 || f.read(f.exe) != oldBinary {
		t.Fatal("an agent that is up to date must not download, replace or restart anything")
	}
}

func TestInstalledServerURL(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	missing := filepath.Join(dir, "missing.json")
	good := write("good.json", `{"server_url": "https://monitor.example.com/api", "employee_id": "abc"}`)
	other := write("other.json", `{"server_url": "https://other.example.com/api"}`)

	if got, err := installedServerURL([]string{missing, good, other}); err != nil || got != "https://monitor.example.com/api" {
		t.Fatalf("the first config found should be used, got %q, %v", got, err)
	}
	if _, err := installedServerURL([]string{missing}); err == nil {
		t.Fatal("no config at all must be an error")
	}
	for name, content := range map[string]string{
		"not json":   `server_url`,
		"no url":     `{"employee_id": "abc"}`,
		"not http":   `{"server_url": "file:///etc/passwd"}`,
		"no host":    `{"server_url": "https:///api"}`,
		"empty json": `{}`,
	} {
		if _, err := installedServerURL([]string{write(name+".json", content)}); err == nil {
			t.Errorf("%s: should be an error", name)
		}
	}
}

func TestAgentProcessesFindsTheLaunchAgentsByUser(t *testing.T) {
	exe := "/Library/Application Support/WinSentinel/agent"
	ps := `    1     0 /sbin/launchd
  612   501 /Library/Application Support/WinSentinel/agent -config /Users/a/Library/Application Support/WinSentinel/configs/agent.yaml
  613   501 /Library/Application Support/WinSentinel/watchdog -config /Users/a/x.yaml -agent /Library/Application Support/WinSentinel/agent
  700   502 /Library/Application Support/WinSentinel/agent -config /Users/b/agent.yaml
  701     0 /Library/Application Support/WinSentinel/agent -system-update
  702   503 /Library/Application Support/WinSentinel/agent-other -config x
`
	want := map[string][]int{"501": {612}, "502": {700}}
	if got := agentProcesses(ps, exe); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
