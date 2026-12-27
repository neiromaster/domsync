package domainlist

import (
	"bytes"
	"testing"
)

func FuzzParseLocal(f *testing.F) {
	f.Add([]byte("[media]\n+.example.com\n-*.old.example\n# note\n"))
	f.Add([]byte("\xef\xbb\xbfflat.example\r\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		lf, err := ParseLocal(data, "fuzz")
		if err != nil {
			return
		}
		plan, err := BuildPlan(Input{Local: lf, OtherSection: "other"})
		if err != nil {
			return
		}
		checkRoundTrip(t, plan)
	})
}

func FuzzParseRemote(f *testing.F) {
	f.Add([]byte("# [a]\n+.example.com\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		remote, err := ParseRemote(data, "fuzz")
		if err != nil {
			return
		}
		local, err := ParseLocal([]byte("[main]\nfixed.example\n"), "local")
		if err != nil {
			t.Fatal(err)
		}
		plan, err := BuildPlan(Input{Local: local, Remote: remote, OtherSection: "other"})
		if err != nil {
			t.Fatal(err)
		}
		checkRoundTrip(t, plan)
	})
}

func checkRoundTrip(t *testing.T, plan *Plan) {
	t.Helper()
	l, r := RenderLocal(plan), RenderRemote(plan)
	local, err := ParseLocal(l, "local")
	if err != nil {
		t.Fatal(err)
	}
	remote, err := ParseRemote(r, "remote")
	if err != nil {
		t.Fatal(err)
	}
	next, err := BuildPlan(Input{Local: local, Remote: remote, OtherSection: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(l, RenderLocal(next)) || !bytes.Equal(r, RenderRemote(next)) {
		t.Fatal("second sync would rewrite output")
	}
}
