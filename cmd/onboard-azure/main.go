// onboard-azure adds an existing Entra ID user to an Entra group and assigns
// an Azure RBAC role. It deliberately delegates authentication to Azure CLI;
// no credentials are read from flags, files, or environment variables.
//
// Examples:
//
//	go run ./cmd/onboard-azure --email user@company.com --entra-group Engineering
//	go run ./cmd/onboard-azure --email user@company.com --entra-group Engineering \
//	  --role Reader --scope /subscriptions/<subscription-id> --apply
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type azureUser struct {
	ID string `json:"id"`
}

type audit struct {
	RequestID string `json:"requestId"`
	Status    string `json:"status"`
	Step      string `json:"step"`

	Timestamp  string `json:"timestamp"`
	Email      string `json:"email"`
	Group      string `json:"entraGroup"`
	Role       string `json:"role"`
	Scope      string `json:"scope"`
	UserID     string `json:"userId"`
	GroupAdded bool   `json:"groupAdded"`
	RoleAdded  bool   `json:"roleAdded"`
}

func main() {
	email := flag.String("email", "", "existing user's email / UPN (required)")
	group := flag.String("entra-group", "", "existing Entra ID security group name or object ID (required)")
	role := flag.String("role", "Reader", "Azure RBAC role to assign")
	scope := flag.String("scope", "", "RBAC scope, e.g. /subscriptions/<id> (required with --apply)")
	apply := flag.Bool("apply", false, "perform changes; otherwise print the planned actions")
	flag.Parse()

	if *email == "" || *group == "" {
		fail("--email and --entra-group are required")
	}
	if !strings.Contains(*email, "@") {
		fail("--email must be a valid email/UPN")
	}
	if *apply && *scope == "" {
		fail("--scope is required with --apply to prevent an accidental broad role assignment")
	}

	fmt.Printf("Onboarding request: %s -> group %q", *email, *group)
	if *scope != "" {
		fmt.Printf(", role %q at %s", *role, *scope)
	}
	fmt.Println()

	if !*apply {
		fmt.Println("DRY RUN: no Azure resources or identities will be changed.")
		fmt.Println("Would: resolve the user with Azure CLI")
		fmt.Printf("Would: add the user to Entra group %q if absent\n", *group)
		if *scope != "" {
			fmt.Printf("Would: assign %q at %s if absent\n", *role, *scope)
		}
		fmt.Println("Re-run with --apply and an explicit --scope after reviewing the plan.")
		fmt.Println("RESULT: dry run")
		return
	}

	entry := audit{Email: *email, Group: *group, Role: *role, Scope: *scope}
	if err := provision(".", &entry, azureCLI); err != nil {
		fail("%v", err)
	}
	fmt.Println("RESULT:", strings.ToLower(strings.ReplaceAll(entry.Status, "_", " ")))
}

func azureCLI(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "az", args...)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return out, err
}

type runner func(...string) ([]byte, error)

func provision(dir string, a *audit, run runner) (err error) {
	now := time.Now().UTC()
	a.Timestamp = now.Format(time.RFC3339Nano)
	f, err := os.CreateTemp(dir, "onboarding-audit-"+now.Format("20060102T150405Z")+"-*.json")
	if err != nil {
		return fmt.Errorf("reserve audit: %w", err)
	}
	path := f.Name()
	if err = f.Close(); err != nil {
		return err
	}
	a.RequestID = strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "onboarding-audit-"), ".json")
	fmt.Println("Audit:", path)
	a.Status = "IN_PROGRESS"
	a.Step = "account"
	if err = save(path, a); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = fmt.Errorf("%s: %w", a.Step, err)
			a.Status = "FAILED"
			if a.GroupAdded || a.RoleAdded {
				a.Status = "PARTIALLY_APPLIED"
			} else if a.Step == "add group" || a.Step == "assign role" {
				a.Status = "UNKNOWN"
			}
		}
		err = errors.Join(err, save(path, a))
	}()
	if _, err = run("account", "show", "-o", "none"); err != nil {
		return err
	}
	a.Step = "resolve user"
	data, err := run("ad", "user", "show", "--id", a.Email, "-o", "json")
	if err != nil {
		return err
	}
	var user azureUser
	if json.Unmarshal(data, &user) != nil || user.ID == "" {
		return errors.New("invalid Entra user response")
	}
	a.UserID = user.ID
	a.Step = "check membership"
	data, err = run("ad", "group", "member", "check", "--group", a.Group, "--member-id", a.UserID, "--query", "value", "-o", "tsv")
	if err != nil {
		return err
	}
	member := strings.ToLower(strings.TrimSpace(string(data)))
	if member != "true" && member != "false" {
		return errors.New("invalid membership response")
	}
	// Complete both reads before granting any access.
	a.Step = "check role"
	data, err = run("role", "assignment", "list", "--assignee", a.UserID, "--scope", a.Scope, "--role", a.Role, "-o", "json")
	if err != nil {
		return err
	}
	var roles []struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(data, &roles) != nil || roles == nil {
		return errors.New("invalid role list")
	}
	for _, role := range roles {
		if role.ID == "" {
			return errors.New("missing assignment ID")
		}
	}
	if member == "false" {
		a.Step = "add group"
		if err = save(path, a); err != nil {
			return err
		}
		if _, err = run("ad", "group", "member", "add", "--group", a.Group, "--member-id", a.UserID); err != nil {
			return err
		}
		a.GroupAdded = true
	}
	if len(roles) == 0 {
		a.Step = "assign role"
		if err = save(path, a); err != nil {
			return err
		}
		if _, err = run("role", "assignment", "create", "--assignee-object-id", a.UserID, "--assignee-principal-type", "User", "--role", a.Role, "--scope", a.Scope, "-o", "none"); err != nil {
			return err
		}
		a.RoleAdded = true
	}
	a.Step = "complete"
	a.Status = "NO_CHANGES"
	if a.GroupAdded || a.RoleAdded {
		a.Status = "APPLIED"
	}
	return nil
}

// Replace the snapshot atomically so a failed write preserves the previous state.
func save(path string, a *audit) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".onboarding-audit-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(a)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "Error: "+format+"\n", args...)
	os.Exit(1)
}
