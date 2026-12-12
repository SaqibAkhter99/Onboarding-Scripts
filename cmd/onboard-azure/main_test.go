package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProvision(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name, member, roles, status string
		mutations                   int
	}{
		{"invalid membership", "", "[]", "FAILED", 0},
		{"invalid roles", "false", "null", "FAILED", 0},
		{"missing roles", "false", "", "FAILED", 0},
		{"bad assignment", "false", "[{}]", "FAILED", 0},
		{"existing", "True", `[{"id":"r"}]`, "NO_CHANGES", 0},
		{"new", "False", "[ ]", "APPLIED", 2},
		{"partial", "false", "[]", "PARTIALLY_APPLIED", 2},
		{"timeout", "true", "[]", "UNKNOWN", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			entry := audit{Email: "test@example.invalid"}
			run := func(args ...string) ([]byte, error) {
				switch strings.Join(args[:2], " ") {
				case "account show":
					return nil, nil
				case "ad user":
					return []byte(`{"id":"user"}`), nil
				case "ad group":
					if args[3] == "check" {
						return []byte(tc.member), nil
					}
				case "role assignment":
					if args[2] == "list" {
						return []byte(tc.roles), nil
					}
					count++
					if tc.name == "partial" || tc.name == "timeout" {
						return nil, context.DeadlineExceeded
					}
					return nil, nil
				default:
					t.Fatal(args)
				}
				count++
				return nil, nil
			}
			err := provision(dir, &entry, run)
			ok := tc.status == "APPLIED" || tc.status == "NO_CHANGES"
			if (err == nil) != ok || count != tc.mutations {
				t.Fatalf("err=%v mutations=%d", err, count)
			}
			path := filepath.Join(dir, "onboarding-audit-"+entry.RequestID+".json")
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var got audit
			if json.Unmarshal(b, &got) != nil || got != entry || got.Status != tc.status {
				t.Fatalf("bad audit %s", b)
			}
			if tc.name == "partial" && (!got.GroupAdded || got.RoleAdded || got.Step != "assign role") {
				t.Fatal(got)
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatal("audit not private")
			}
		})
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != len(cases) {
		t.Fatal("audit collision or leftover temporary files")
	}
}

func TestAuditRequired(t *testing.T) {
	err := provision(filepath.Join(t.TempDir(), "missing"), &audit{}, func(...string) ([]byte, error) { t.Fatal("CLI called without audit"); return nil, nil })
	if err == nil {
		t.Fatal("expected audit failure")
	}
}
