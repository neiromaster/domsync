package domainlist

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func local(t *testing.T, src string) *LocalFile {
	t.Helper()
	lf, err := ParseLocal([]byte(src), "domains.txt")
	if err != nil {
		t.Fatal(err)
	}
	return lf
}

func TestBuildPlanUnionPutsRemoteOnlyInOther(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:        local(t, "[media]\n+.a.com\n"),
		Remote:       []string{"+.a.com", "+.z.com"},
		OtherSection: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Sections[1].Name != "other" || !reflect.DeepEqual(plan.Sections[1].Patterns, []string{"+.z.com"}) {
		t.Fatalf("sections = %+v", plan.Sections)
	}
	if len(plan.RouterAdded) != 0 {
		t.Fatalf("router added = %v, want none", plan.RouterAdded)
	}
	if !reflect.DeepEqual(plan.LocalAdded, []string{"+.z.com"}) {
		t.Fatalf("local added = %v", plan.LocalAdded)
	}
}

func TestBuildPlanMove(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:        local(t, "[media]\n-+.s.com\n[misc]\n+.s.com\n"),
		Remote:       []string{"+.s.com"},
		OtherSection: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.LocalMoved) != 1 || plan.LocalMoved[0].From != "media" || plan.LocalMoved[0].To != "misc" {
		t.Fatalf("moved = %+v", plan.LocalMoved)
	}
	if len(plan.Sections[0].Patterns) != 0 {
		t.Fatalf("media should be empty: %+v", plan.Sections[0])
	}
}

func TestBuildPlanMoveWithoutRemoteIsNotAMove(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:        local(t, "[media]\n-+.s.com\n[misc]\n+.s.com\n"),
		OtherSection: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.LocalMoved) != 0 {
		t.Fatalf("moved = %+v, want none", plan.LocalMoved)
	}
	if !reflect.DeepEqual(plan.RouterAdded, []string{"+.s.com"}) {
		t.Fatalf("router added = %v", plan.RouterAdded)
	}
}

func TestBuildPlanDeleteRemoteOnly(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:        local(t, "[media]\n-+.z.com\n+.a.com\n"),
		Remote:       []string{"+.z.com", "+.a.com"},
		OtherSection: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.RouterRemoved, []string{"+.z.com"}) {
		t.Fatalf("router removed = %v", plan.RouterRemoved)
	}
}

func TestBuildPlanDeleteRemovesFromRouterAndSnapshot(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:        local(t, "[media]\n+.keep.com\n-+.old.com\n"),
		Remote:       []string{"+.old.com", "+.keep.com"},
		OtherSection: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.RouterRemoved, []string{"+.old.com"}) {
		t.Fatalf("router removed = %v", plan.RouterRemoved)
	}
	if !reflect.DeepEqual(plan.LocalRemoved, []string{"+.old.com"}) {
		t.Fatalf("local removed = %v", plan.LocalRemoved)
	}
}

func TestBuildPlanMoveIsNotALocalRemoval(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:        local(t, "[media]\n-+.x.com\n[misc]\n+.x.com\n"),
		Remote:       []string{"+.x.com"},
		OtherSection: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.LocalRemoved) != 0 {
		t.Fatalf("local removed = %v, want none", plan.LocalRemoved)
	}
	if len(plan.LocalMoved) != 1 || plan.LocalMoved[0].Pattern != "+.x.com" {
		t.Fatalf("moved = %+v, want one move of +.x.com", plan.LocalMoved)
	}
}

func TestBuildPlanMissingDeleteTargetIsNotALocalRemoval(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:        local(t, "[media]\n+.keep.com\n-+.nowhere.com\n"),
		Remote:       []string{"+.keep.com"},
		OtherSection: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.LocalRemoved) != 0 {
		t.Fatalf("local removed = %v, want none", plan.LocalRemoved)
	}
	if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "not found") {
		t.Fatalf("warnings = %v", plan.Warnings)
	}
}

func TestBuildPlanSameSectionNegativeWarns(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:        local(t, "[media]\n+.a.com\n-+.a.com\n"),
		Remote:       nil,
		OtherSection: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "redundant") {
		t.Fatalf("warnings = %v", plan.Warnings)
	}
}

func TestBuildPlanMissingDeleteTargetWarns(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:        local(t, "[media]\n-+.gone.com\n+.a.com\n"),
		Remote:       nil,
		OtherSection: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "not found") {
		t.Fatalf("warnings = %v", plan.Warnings)
	}
}

func TestBuildPlanErrors(t *testing.T) {
	tests := []struct {
		name  string
		local string
		other string
		want  string
	}{
		{"duplicate positive", "[a]\n+.x.com\n[b]\n+.x.com\n", "other", "duplicate"},
		{"duplicate negative", "[a]\n-+.x.com\n-+.x.com\n", "other", "duplicate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := BuildPlan(Input{Local: local(t, tt.local), OtherSection: tt.other})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestBuildPlanRequiresOtherSection(t *testing.T) {
	_, err := BuildPlan(Input{Local: local(t, "[media]\n+.a.com\n")})
	if err == nil || !strings.Contains(err.Error(), "other_section") {
		t.Fatalf("error = %v", err)
	}
}

func TestBuildPlanFlatAppendsRemote(t *testing.T) {
	plan, err := BuildPlan(Input{Local: local(t, "+.a.com\n"), Remote: []string{"+.z.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.Flat, []string{"+.a.com", "+.z.com"}) {
		t.Fatalf("flat = %v", plan.Flat)
	}
}

func TestGoldenBasic(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "basic", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	lf, err := ParseLocal(read("local.txt"), "local.txt")
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := lf.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := prepared.BuildPlan(read("remote.txt"), "remote.txt", "other")
	if err != nil {
		t.Fatal(err)
	}
	if got := RenderLocal(plan); !bytes.Equal(got, read("want-local.txt")) {
		t.Fatalf("local render mismatch:\n%s", got)
	}
	if got := RenderRemote(plan); !bytes.Equal(got, read("want-remote.txt")) {
		t.Fatalf("remote render mismatch:\n%s", got)
	}
	if !reflect.DeepEqual(plan.LocalAdded, []string{"+.old-domain.com"}) {
		t.Fatalf("local added = %v", plan.LocalAdded)
	}
	wantMoves := []Move{{Pattern: "+.servarr.com", From: "media", To: "misc"}}
	if !reflect.DeepEqual(plan.LocalMoved, wantMoves) {
		t.Fatalf("local moved = %+v", plan.LocalMoved)
	}
	if !reflect.DeepEqual(plan.RouterAdded, []string{"+.example.org"}) {
		t.Fatalf("router added = %v", plan.RouterAdded)
	}
	if len(plan.RouterRemoved) != 0 {
		t.Fatalf("router removed = %v, want none", plan.RouterRemoved)
	}
}

func TestBuildPlanBootstrapsEmptyLocalFromRemote(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:  local(t, ""),
		Remote: []string{"+.b.com", "+.a.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.HasSections || !reflect.DeepEqual(plan.Flat, []string{"+.a.com", "+.b.com"}) {
		t.Fatalf("plan = %+v", plan)
	}
	if !reflect.DeepEqual(plan.LocalAdded, []string{"+.a.com", "+.b.com"}) {
		t.Fatalf("local added = %v", plan.LocalAdded)
	}
	if len(plan.RouterAdded) != 0 || len(plan.RouterRemoved) != 0 {
		t.Fatalf("router changes = %v/-%v", plan.RouterAdded, plan.RouterRemoved)
	}
}

func TestBuildPlanEmptyEverythingIsANoop(t *testing.T) {
	plan, err := BuildPlan(Input{Local: local(t, "")})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Count() != 0 || len(RenderLocal(plan)) != 0 || len(RenderRemote(plan)) != 0 {
		t.Fatalf("plan = %+v local=%q remote=%q", plan, RenderLocal(plan), RenderRemote(plan))
	}
}

func TestBuildPlanRefusesToEmptyRouter(t *testing.T) {
	_, err := BuildPlan(Input{Local: local(t, "-+.a.com\n"), Remote: []string{"+.a.com"}})
	if err == nil || !strings.Contains(err.Error(), "refusing to write an empty domain list") {
		t.Fatalf("error = %v", err)
	}
}

func TestPlanRoundTrip(t *testing.T) {
	plan, err := BuildPlan(Input{
		Local:        local(t, "# top\n[media]\n+.a.com\n[misc]\n+.b.com\n-+.z.com\n"),
		Remote:       []string{"+.z.com"},
		OtherSection: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	reparsed, err := ParseLocal(RenderLocal(plan), "domains.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(reparsed.Negatives) != 0 {
		t.Fatalf("directives must not survive: %+v", reparsed.Negatives)
	}
	if got := reparsed.Sections[0].Entries; !reflect.DeepEqual(got, []string{"+.a.com"}) {
		t.Fatalf("entries = %v", got)
	}
}

func BenchmarkParseAndPlan(b *testing.B) {
	workloads := []struct {
		name         string
		count        int
		remoteOffset int
		deletions    int
		sectioned    bool
	}{
		{name: "matched-10k", count: 10000},
		{name: "matched-100k", count: 100000},
		{name: "disjoint-10k", count: 10000, remoteOffset: 10000},
		{name: "partial-10k", count: 10000, remoteOffset: 5000},
		{name: "sectioned-10k", count: 10000, remoteOffset: 5000, sectioned: true},
		{name: "delete-10k", count: 10000, deletions: 10000},
	}
	for _, workload := range workloads {
		b.Run(workload.name, func(b *testing.B) {
			var local, remote strings.Builder
			for i := range workload.count {
				if workload.sectioned && i%1000 == 0 {
					fmt.Fprintf(&local, "[section-%d]\n# section comment\n", i/1000)
				}
				fmt.Fprintf(&local, "host%06d.example\n", i)
				fmt.Fprintf(&remote, "host%06d.example\n", i+workload.remoteOffset)
			}
			for i := range workload.deletions {
				fmt.Fprintf(&local, "-delete%06d.example\n", i)
				fmt.Fprintf(&remote, "delete%06d.example\n", i)
			}
			localData, remoteData := []byte(local.String()), []byte(remote.String())

			b.ReportAllocs()
			for b.Loop() {
				localFile, err := ParseLocal(localData, "local.txt")
				if err != nil {
					b.Fatal(err)
				}
				prepared, err := localFile.Prepare()
				if err != nil {
					b.Fatal(err)
				}
				plan, err := prepared.BuildPlan(remoteData, "remote.txt", "other")
				if err != nil {
					b.Fatal(err)
				}
				if got := plan.Count(); got != workload.count+workload.remoteOffset {
					b.Fatalf("plan count = %d, want %d", got, workload.count+workload.remoteOffset)
				}
				if len(plan.RouterRemoved) != workload.deletions || len(plan.LocalRemoved) != workload.deletions {
					b.Fatalf("removal counts (router, local) = (%d, %d), want %d each", len(plan.RouterRemoved), len(plan.LocalRemoved), workload.deletions)
				}
			}
		})
	}
}
