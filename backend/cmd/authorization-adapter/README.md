# Sub2API model authorization discovery

This optional supplier process exposes the agent-infra V1 manifest and model authorization discovery routes. Each installation serves one operator-approved instance ID and one service identity. The default Sub2API server image and command do not start the Adapter.

Build from the supplier repository root.

```sh
docker buildx build --platform linux/amd64 --target authorization-adapter --output type=oci,dest=adapter.oci .
```

For a local binary and package tests, use the same Go version declared in `backend/go.mod`.

```sh
cd backend
go test ./cmd/authorization-adapter
CGO_ENABLED=0 go build -trimpath -o /tmp/sub2api-authorization-adapter ./cmd/authorization-adapter
```

The executable requires `-config` pointing to a JSON file and `-database-url-file` pointing to a mounted PostgreSQL connection string. It listens on loopback by default. Configure `-listen` for the supplier's network and place it behind the approved HTTPS origin. The operator provides these JSON properties.

| Property | Value |
| --- | --- |
| `instanceId` | Exact platform registration ID. Use a separate instance configuration for each model endpoint. |
| `serviceTokenSha256` | Hex SHA-256 of the exact unprefixed service bearer. Deliver the high-entropy bearer to the platform using its write-only credential channel. |
| `accounts` | Object mapping each trusted platform employee to their verified Sub2API user ID. An empty object allows no subjects. |
| `agentAccounts` | Optional, separate mapping from the platform Agent ID to the Sub2API account approved to pay for that Agent. An empty object enables the typed protocol with no mapped Agents. |
| `eligibleGroupIds` | Nonempty array of supplier-approved positive group IDs for this instance. |
| `authorizationVersions` | Optional mapping from canonical decimal Key IDs to their immutable issuer versions. Publish a version only when the issuer can identify that exact authorization for this installation. |

The discovery query runs as a dedicated read-only database role. Grant schema usage and column-level SELECT on `public.users(id,status,deleted_at,restrict_public_groups)`, `public.groups(id,status,deleted_at,is_exclusive,subscription_type)`, `public.api_keys(id,user_id,group_id,status,quota,quota_used,expires_at,deleted_at)`, `public.user_allowed_groups(user_id,group_id)`, and `public.user_subscriptions(user_id,group_id,status,expires_at,deleted_at)`. Use a protected connection and supply the database credentials separately from the mapping. Configuration takes effect when this process starts.

All routes authenticate the discovery service. Manifest validation checks access to the query columns. Discovery requires an active user, active group, and an active unexpired key with remaining quota. For standard public groups, the default grants access unless the account restricts public groups. Restricted public groups and exclusive standard groups require the user's explicit group membership. A subscription group requires a current active, unexpired subscription for the same user and group. An ungrouped key cannot match the configured eligible groups. These decisions follow `User.CanBindGroup` and `GetActiveByUserIDAndGroupID` in this supplier revision. The gateway evaluates live balance, billing limits, model access and service availability on the actual inference request.

This candidate returns items in ascending numeric Key ID for both endpoint configurations. The supplier must confirm the intended ordering and eligible groups for each production endpoint. Unknown subjects and inactive accounts receive 403. Active accounts without candidates receive an empty list. More than 256 candidates or a failed database read yields 503. Responses include only references and generated display names.

Set `SUB2API_ADAPTER_TEST_DSN` to a disposable, migrated PostgreSQL database to run `TestPostgresPersistentEntitlements`. The test keeps its data in a rolled-back transaction and checks that revocation, user restrictions and subscription expiry take effect while the Key remains active.

With `authorizationVersions` configured, `POST /v2/model-authorizations` takes the same trusted subject with `schemaVersion: 2`. It returns the currently entitled, mapped items in supplier order, each with its issuer version. Without the mapping this route returns 404. The provider continues to serve the V1 response for existing callers.

When `agentAccounts` and `authorizationVersions` are configured, `POST /v3/model-authorizations` accepts `schemaVersion: 3`, a trusted `subjectId` and the exact `purpose` (`personal` or `agent-default`). The response echoes all three plus the instance ID. The Agent and employee maps are independent even for identical IDs. The caller derives the Agent ID from its authorized platform resource. The supplier must verify the mapping before adding an entry.

A caller verifying a manual Key can request `GET /v1/sub2api/billing?include=authorization_ref` at the trusted gateway for this instance with the supplied Key. The optional `authorization_ref` comes from the authenticated Key's database ID. Require an exact match in the same instance's fresh typed directory for the intended payer before accepting the Key. The discovery service receives only the payer and purpose. No model requests are needed for this identity check.

Versioned execution material delivery and per-channel billing acceptance require independent verification.

## Supplier image release

The `Authorization Adapter` workflow checks every pull request with read-only permissions. It applies the entitlement-test migrations to a disposable local PostgreSQL database owned by a non-superuser role, then runs the Adapter race tests, vet and authenticated billing-reference route tests. The same checks must pass before an image is published.

After supplier review and release approval, the supplier creates an `authorization-adapter-v*` tag on the approved commit. Only that tag push enables the publishing job's package-write permission. It builds the existing `authorization-adapter` Dockerfile target for `linux/amd64` and records `ghcr.io/<owner>/<repository>-authorization-adapter@sha256:<digest>` in the run summary, with source and revision labels. Deployments must use that recorded digest. A pull request does not publish an image; publishing does not register or enable an instance in agent-infra.
