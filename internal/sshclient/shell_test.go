package sshclient

import "testing"

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"/etc/openclash/x.txt": `'/etc/openclash/x.txt'`,
		"a'b":                  `'a'\''b'`,
		"$(touch pwn)":         `'$(touch pwn)'`,
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParsePathRecordsRejectsMalformedResponses(t *testing.T) {
	paths := []PathRequest{{Path: "/a"}, {Path: "/b"}}
	for name, output := range map[string]string{
		"missing record":     "0 +/a\x00",
		"truncated record":   "0 +/a\x001 +/b",
		"duplicate ordinal":  "0 +/a\x000 +/b\x00",
		"reordered record":   "1 +/b\x000 +/a\x00",
		"invalid path":       "0 +/a\x001 +relative\x00",
		"embedded newline":   "0 +/a\x001 +/b\nc\x00",
		"unknown status":     "0 +/a\x001 ?/b\n\x00",
		"unsolicited record": "0 +/a\x001 +/b\x002 +/c\x00",
	} {
		t.Run(name, func(t *testing.T) {
			results, err := parsePathRecords(output, paths, false)
			if err == nil || len(results) != 0 {
				t.Fatalf("expected the entire response rejected, got %+v, %v", results, err)
			}
		})
	}
}

func TestParsePathRecordsKeepsOnlyCompletePrefixOnTransportError(t *testing.T) {
	paths := []PathRequest{{Path: "/a"}, {Path: "/b"}, {Path: "/c"}}
	results, err := parsePathRecords("0 +/a\x001 -invalid backup path\n\x002 +/c", paths, true)
	if err != nil || len(results) != 2 || results[0].Real != "/a" || results[0].Err != nil ||
		results[1].Err == nil || results[1].Err.Error() != `cannot resolve remote path "/b": invalid backup path` {
		t.Fatalf("results=%+v, err=%v", results, err)
	}
}
