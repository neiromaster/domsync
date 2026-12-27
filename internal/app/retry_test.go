package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/report"
	"github.com/neiromaster/domsync/internal/testutil/sshtest"
)

func TestRetryPostWriteResumesWithoutSync(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	env := sshtest.Start(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "provider")
	source := filepath.Join(dir, "domains.txt")
	writeTestFile(t, source, "first.example\n")
	cfg := writeRunConfig(t, env, dir, target, "")
	trace := filepath.Join(dir, "trace")
	ready := filepath.Join(dir, "ready")
	post := fmt.Sprintf(`    post_write:
      commands:
        - printf A >> '%s'
        - test -f '%s' && printf B >> '%s'
        - printf C >> '%s'
`, trace, ready, trace, trace)
	writeTestFile(t, cfg, strings.Replace(string(mustRead(t, cfg)), "    files:", post+"    files:", 1))
	run := func(want int, args ...string) report.Report {
		t.Helper()
		var out, stderr bytes.Buffer
		args = append([]string{"--config", cfg, "--no-update-check", "--json"}, args...)
		code := Run(args, strings.NewReader(""), &out, &stderr)
		var rep report.Report
		if code != want || json.Unmarshal(out.Bytes(), &rep) != nil || rep.OK != (want == 0) {
			t.Fatalf("%v: exit=%d, stdout=%s stderr=%s", args, code, out.String(), stderr.String())
		}
		return rep
	}
	run(5)
	writeTestFile(t, source, "pending.example\n")
	run(5, "retry-post-write", "router", "--from=2")
	writeTestFile(t, ready, "yes")
	preview := run(0, "--dry-run", "retry-post-write", "router", "--from=2")
	if !preview.DryRun || len(preview.Servers) != 1 || len(preview.Servers[0].Commands) != 2 ||
		!preview.Servers[0].Commands[0].Skipped || !preview.Servers[0].Commands[1].Skipped || string(mustRead(t, trace)) != "A" {
		t.Fatalf("unexpected preview %+v, trace=%q", preview, mustRead(t, trace))
	}
	rep := run(0, "retry-post-write", "router", "--from=2")
	if rep.Changed || len(rep.Servers) != 1 || len(rep.Servers[0].Files) != 0 || len(rep.Servers[0].Commands) != 2 {
		t.Fatalf("unexpected retry report %+v", rep)
	}
	if string(mustRead(t, trace)) != "ABC" || string(mustRead(t, source)) != "pending.example\n" || string(mustRead(t, target)) != "first.example\n" {
		t.Fatalf("trace=%q source=%q target=%q", mustRead(t, trace), mustRead(t, source), mustRead(t, target))
	}
}

func TestRetryPostWriteRejectsInvalidSelection(t *testing.T) {
	for _, tc := range []struct {
		name, server, from, policy string
		disabled                   bool
	}{
		{"unknown", "other", "1", "on_change", false},
		{"disabled", "router", "1", "on_change", true},
		{"never", "router", "1", "never", false},
		{"zero", "router", "0", "always", false},
		{"out of range", "router", "2", "always", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := setupServers(t, []serverSpec{{
				name: "router", disabled: tc.disabled, postRun: tc.policy,
				files: []pairSpec{{source: "domains", target: "/provider"}},
			}})
			var out, stderr bytes.Buffer
			code := Run([]string{"--json", "--config", cfg, "retry-post-write", tc.server, "--from=" + tc.from}, strings.NewReader(""), &out, &stderr)
			var rep report.Report
			if code != 1 || json.Unmarshal(out.Bytes(), &rep) != nil || rep.Error == nil || len(rep.Servers) != 0 {
				t.Fatalf("code=%d out=%q stderr=%q", code, out.String(), stderr.String())
			}
		})
	}
}

func TestRetryPostWriteHelpWithoutServer(t *testing.T) {
	var out, stderr bytes.Buffer
	code := Run([]string{"retry-post-write", "--help"}, strings.NewReader(""), &out, &stderr)
	if code != 0 || !strings.Contains(out.String(), "--from") {
		t.Fatalf("exit=%d out=%q stderr=%q", code, out.String(), stderr.String())
	}
}

func TestRetryChecksOnlySelectedCredentials(t *testing.T) {
	cfg, runners := setupServers(t, []serverSpec{
		{name: "live", files: []pairSpec{{source: "live", target: "/live"}}},
		{name: "other", files: []pairSpec{{source: "other", target: "/other"}}},
	})
	body := string(mustRead(t, cfg))
	writeTestFile(t, cfg, strings.Replace(body, "./key", "./missing", 1))
	if _, err := config.Load(cfg); err == nil {
		t.Fatal("normal sync should reject missing key")
	}
	cli := CLI{Config: cfg, RetryPostWrite: &RetryPostWriteCmd{Server: "other", From: 1}}
	rep, err := retryPostWrite(t.Context(), cli, dialRunners(t, runners))
	if err != nil || !rep.OK || len(rep.Servers) != 1 || rep.Servers[0].Name != "other" || len(rep.Servers[0].Commands) != 1 {
		t.Errorf("retry with unrelated missing key: %+v %v", rep, err)
	}
	cli.RetryPostWrite.Server = "live"
	if _, err := retryPostWrite(t.Context(), cli, dialNever(t)); err == nil {
		t.Fatal("retry ignored missing key for selected server")
	}
	cli.DryRun = true
	preview, err := retryPostWrite(t.Context(), cli, dialNever(t))
	if err != nil || !preview.DryRun || len(preview.Servers[0].Commands) != 1 {
		t.Fatalf("preview needs credentials: %+v %v", preview, err)
	}
}
