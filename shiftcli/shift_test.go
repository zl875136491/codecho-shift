package shiftcli

import (
	"github.com/zl875136491/codecho-shift/store"
	"strings"
	"testing"
)

func TestFormatShiftListNestedAndExternalRepos(t *testing.T) {
	entries := []shiftListEntry{
		{
			Project: store.ShiftProject{
				ProjectShiftID: "shf_alpha000000000000000001",
				Name:           "stor_new_feature",
				DefaultEnv:     "prod",
			},
			Repos: []store.ProjectRepo{
				{Name: "stor_new_feature", Path: "/Users/alice/work/stor_new_feature", IsPrimary: true},
				{Name: "source_code/storagent", Path: "/Users/alice/work/stor_new_feature/source_code/storagent", Role: "backend"},
			},
		},
		{
			Project: store.ShiftProject{
				ProjectShiftID: "shf_beta0000000000000000002",
				Name:           "codecho",
			},
			Repos: []store.ProjectRepo{
				{Name: "codecho", Path: "/Users/alice/codecho", IsPrimary: true},
				{Name: "external-clone", Path: "/tmp/external-clone"},
			},
		},
	}

	compact := formatShiftList(entries, shiftListFormatOptions{
		HomeDir:   "/Users/alice",
		FullPaths: false,
		Color:     false,
	})
	for _, want := range []string{
		"Shift Projects (2)",
		"stor_new_feature  shf_alpha000000000000000001  ·  2 repos  ·  env=prod",
		"  ├─ stor_new_feature [PRIMARY]  ~/work/stor_new_feature",
		"  └─ source_code/storagent [backend]",
		"codecho           shf_beta0000000000000000002  ·  2 repos",
		"  ├─ codecho [PRIMARY]  ~/codecho",
		"  └─ external-clone     /tmp/external-clone",
	} {
		if !strings.Contains(compact, want) {
			t.Fatalf("compact output missing %q:\n%s", want, compact)
		}
	}
	if strings.Contains(compact, "remote:-") {
		t.Fatalf("unexpected remote:- placeholder in compact output:\n%s", compact)
	}
	if strings.Contains(compact, "~/work/stor_new_feature/source_code/storagent") {
		t.Fatalf("nested subrepo should omit redundant primary path prefix by default:\n%s", compact)
	}

	full := formatShiftList(entries, shiftListFormatOptions{
		HomeDir:   "/Users/alice",
		FullPaths: true,
		Color:     false,
	})
	if !strings.Contains(full, "/Users/alice/work/stor_new_feature/source_code/storagent") {
		t.Fatalf("expected full path with FullPaths=true:\n%s", full)
	}
}
