# Onboarding Scripts

Go utilities for safely automating new-employee access provisioning across Microsoft Entra ID, Azure RBAC, Bitbucket Data Center, and Microsoft Teams.

The scripts are intentionally dry-run by default. They provide a repeatable, auditable alternative to manual access requests while keeping credentials out of source code and command-line arguments.

## Included tools

| Command | Purpose |
| --- | --- |
| `cmd/onboard-azure` | Adds an existing Entra ID user to a group, grants an Azure RBAC role at an explicit scope, and writes an owner-only local audit record. |
| `cmd/teams-bitbucket-onboard` | Adds an existing Bitbucket Data Center user to a group and can send a completion notification to a Microsoft Teams webhook. |

## Prerequisites

- Go 1.20 or later
- Azure CLI, authenticated with `az login`, for Azure/Entra operations
- Entra group-management rights plus Owner, User Access Administrator, or RBAC Administrator at the selected Azure scope
- Bitbucket Data Center/Server token belonging to a Bitbucket administrator
- Optional Microsoft Teams incoming workflow/webhook URL for status notifications

## Build and test

Run these commands from the repository root. The tests use simulated Azure CLI and HTTP responses.

```bash
go test -race ./...
go vet ./...
go build -o bin/onboard-azure ./cmd/onboard-azure
go build -o bin/teams-bitbucket-onboard ./cmd/teams-bitbucket-onboard
```

Use the compiled binaries in automation. The `go run` wrapper does not preserve the program's exit codes.

## Azure and Entra onboarding

Preview the proposed change first:

```bash
./bin/onboard-azure \
  --email user@company.com \
  --entra-group Engineering \
  --role Reader \
  --scope "/subscriptions/<subscription-id>/resourceGroups/<resource-group>"
```

Apply the change after review:

```bash
./bin/onboard-azure \
  --email user@company.com \
  --entra-group Engineering \
  --role Reader \
  --scope "/subscriptions/<subscription-id>/resourceGroups/<resource-group>" \
  --apply
```

Use the narrowest possible Azure scope. A resource-group scope is generally safer than granting access across an entire subscription.
Each Azure CLI invocation has a 60-second timeout. Both membership and role lookups must succeed before any changes begin.

Each apply request reserves an owner-only `onboarding-audit-*.json` file in the working directory. The command stops if it cannot initialize the audit. It replaces the snapshot before each change and at completion. Keep these files in a private, persistent directory.

- `APPLIED` and `NO_CHANGES` indicate success.
- `FAILED` indicates a failed preflight check.
- `PARTIALLY_APPLIED` means a change was confirmed before a later failure.
- `UNKNOWN` means a write could not be confirmed. An interrupted process or failed audit update may leave an `IN_PROGRESS` snapshot.

Check actual membership and RBAC state before retrying an interrupted or failed request. The command does not roll back access automatically.

## Bitbucket Data Center and Teams notification

Preview:

```bash
./bin/teams-bitbucket-onboard \
  --bitbucket-url https://bitbucket.company.com \
  --bitbucket-group developers \
  --bitbucket-user jdoe
```

Apply:

```bash
export BITBUCKET_TOKEN="<personal-access-token>"
export TEAMS_WEBHOOK_URL="https://<teams-workflow-webhook>"

./bin/teams-bitbucket-onboard \
  --bitbucket-url https://bitbucket.company.com \
  --bitbucket-group developers \
  --bitbucket-user jdoe \
  --apply
```

The command checks paginated group membership before adding the user. Existing members produce a no-change result without a Teams notification. A notification failure does not undo the membership change. Send a missed notification separately.

This integration is for Bitbucket Data Center/Server. Bitbucket Cloud has a different administration and provisioning model; use Atlassian Administration or the organization’s approved provisioning integration instead.

## Security notes

- Do not commit access tokens, Teams webhook URLs, or generated audit records.
- Store production secrets in Azure Key Vault and inject them at runtime.
- Use a managed identity when these scripts become Azure Functions or Container App workers; because this tool shells out to `az`, the worker must authenticate with `az login --identity` first.
- Put a Teams bot or authenticated workflow in front of the workers; do not expose the scripts directly on the public internet.
- Preserve approvals and audit records for every provisioning request.

## Exit codes

- `0`: completed successfully (including dry run).
- `1`: validation or provisioning error.
- `2`: Bitbucket change succeeded, but Teams notification failed.
