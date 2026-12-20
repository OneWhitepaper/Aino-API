# MoMo bot pilot workspaces

MoMo bot uses the customer's OmniFlow account and provisions one personal workspace per account. The dashboard shows **MoMo bot** after an operator grants pilot access. An operator can offer an eligible account a one-time hosting trial, or the customer can buy hosting under `/purchase?tab=hosting`. The first term starts when the workspace is ready. Managed chat charges the existing model balance. See [MoMo hosting billing](MOMO_HOSTING_BILLING.md) for trials, payment, renewal and refund behavior.

## Set up the pilot

Apply the OmniFlow migrations. Configure a Fleet host and the two managed chat settings. These are empty by default. For a single host, use the three Fleet settings below. To distribute new workspaces across multiple hosts, use `momo.fleet_hosts` in their place.

| Setting | Environment variable | Value |
| --- | --- | --- |
| `momo.fleet_origin` | `MOMO_FLEET_ORIGIN` | An HTTPS origin without a path, credentials, query or fragment. Only loopback fixtures may use HTTP. |
| `momo.fleet_token` | `MOMO_FLEET_TOKEN` | A Fleet service credential of 32–128 base64url characters. |
| `momo.workspace_domain` | `MOMO_WORKSPACE_DOMAIN` | The DNS domain shared with Fleet, without a wildcard, scheme, port or path. |
| `momo.model_id` | `MOMO_MODEL_ID` | An enabled OpenAI-compatible desktop chat option from the OmniFlow model catalog. |
| `momo.model_signing_key` | `MOMO_MODEL_SIGNING_KEY` | An independent 32-byte secret encoded as unpadded base64url. Keep this key stable for the pilot. |
| `momo.trial_days` | `MOMO_TRIAL_DAYS` | Optional duration of a hosting trial, from 1 to 30 days. The default `0` disables new grants. |

### Configure more than one host

Remove the three single-host settings, including their environment overrides, before setting `momo.fleet_hosts`. Every OmniFlow API replica must use the same list. Each entry needs a stable lowercase DNS label for its ID and a distinct control origin, workspace domain, and token. The list can contain up to 32 hosts. Capacity is a count from 1 through 512 per host.

```yaml
momo:
  fleet_hosts:
    - id: legacy
      origin: https://fleet.example.com
      token: "<original Fleet token>"
      workspace_domain: workspaces.example.com
      capacity: 10
      drain: true
    - id: west
      origin: https://fleet-west.example.com
      token: "<separate Fleet token>"
      workspace_domain: west.workspaces.example.com
      capacity: 20
```

Replace the example domains and tokens. When upgrading a single-host deployment, keep its original control origin and workspace domain under the ID `legacy`. Migration `270_momo_fleet_placement.sql` pins every existing workspace record to that ID, including grants that have not started. Keep this entry while any of those workspaces are retained. A fresh deployment can name its first host freely. The flat single-host configuration still works; that host's registry enforces its capacity.

For each new workspace, OmniFlow commits the first eligible reservation in list order before it calls Fleet. Reservations for workspaces that are starting, suspended, or waiting to resume count toward capacity. If no host has a slot, the dashboard shows that hosting is waiting for capacity; a first paid term or trial stays pending until the workspace is ready. `drain: true` stops new assignments to a host. Existing assignments can still issue status, stop, and resume requests there. Reducing capacity does not evict a workspace.

A workspace keeps its host, control origin and domain across retry, stop and restart. If the host is down, removed, or configured with a different route, restore connectivity and the original entry before retrying. Do not give another server the same origin or domain to bypass this check. To retire a host with data still on it, plan and verify a recovery of that data and the Fleet registry before changing DNS; there is no automatic cross-host migration. Rotate a host token on both sides without changing its route.

### Prepare each Linux host

Use `docs/verification/momo-saas-linux.md` from the matching **MoMo-bot release branch** for setup, capacity checks, and stopped-workspace backup, export and restore. See the [SaaS delivery guide](MOMO_SAAS_DELIVERY.md) for an end-to-end preproduction walkthrough.

1. Install the MoMo Fleet runtime and initialize Fleet on a supported systemd Linux host with Caddy and nftables. Use `openmausbot fleet init --domain <workspace_domain> --operator <operator-group>`. Give each host its own workspace DNS suffix; point wildcard DNS at that host and verify browser-trusted TLS for its generated workspace sites. Give the control origin a separate DNS name and certificate.
2. Set `MOMO_PORTAL_ORIGIN` to the exact OmniFlow HTTPS origin and `MOMO_FLEET_TOKEN` to that host's token in `/etc/openmausbot/momo-agent.env`. Keep the file root-owned with mode `0600`. Set `MOMO_FLEET_CAPACITY` using measured CPU, memory, disk and recovery headroom. Set OmniFlow's `capacity` no higher than the registry limit minus entries managed outside OmniFlow. The agent counts all registry entries, including retained entries. Restart `openmausbot-fleet.service` after changing these settings. Keep the model signing key in OmniFlow; it is independent of the Fleet tokens.
3. Expose only the exact `POST /momo/workspace` route on the control origin and forward it over `/run/openmausbot/fleet.sock`; preserve the Bearer header and keep it out of logs. Restrict ingress to OmniFlow where possible. Only the trusted ingress and operator should have access to the Unix socket. Verify the public control origin does not forward `/health`, `/workspaces` or other agent routes, and that the managed tenant users cannot reach the socket.
4. Before accepting payments, verify on disposable hosts that each workspace runs under a different Unix user, that a peer cannot read its home or reach its loopback service, and that published CPU, memory and storage limits are enforced. Verify a paid or trial workspace with synthetic data gets a valid HTTPS route; stop it and check for an inactive service and a 503 page; resume it on the original host and verify the original URL and data. Keep stopped data for at least the [export request window](MOMO_HOSTING_BILLING.md#terms-and-support). Rehearse backup and restore with disposable data and retain the matching registry, account ownership and configuration.

## Manage a customer workspace

In **Admin → Users → More → MoMo workspace**, grant access, check Fleet status, suspend, resume, or revoke access for the selected account. The dialog separates pilot access, a billing stop and the last recorded runtime status. It starts with a read of the OmniFlow record, including the Fleet host ID and the last failure category when available. **Check runtime** refreshes the status through the assigned Fleet host when a workspace has been started.

The equivalent admin routes use existing admin authentication, limits and audit records keyed by account and action:

| Endpoint | Effect |
| --- | --- |
| `GET /api/v1/admin/users/:id/momo-workspace` | Read `enabled`, `admitted`, `desired_suspended`, `billing_suspended`, and, when available, `slug`, the last recorded `status`, `fleet_host_id` and `fleet_failure` (`capacity`, `model`, or `unavailable`). |
| `POST /api/v1/admin/users/:id/momo-workspace/grant` | Admit an active account and assign a stable random slug of the form `m-<24 lowercase hex digits>`. A repeat grant keeps the same slug. |
| `POST /api/v1/admin/users/:id/momo-workspace/grant-trial` | Admit an eligible personal account and grant a trial. Repeating the action does not extend the trial. |
| `POST /api/v1/admin/users/:id/momo-workspace/status` | Ask Fleet for runtime status. |
| `POST /api/v1/admin/users/:id/momo-workspace/suspend` | Block workspace and model access immediately and ask Fleet to stop the service. Data is retained. |
| `POST /api/v1/admin/users/:id/momo-workspace/resume` | Lift the operator suspension for an active, admitted account. Without hosting, the workspace stays stopped and checkout becomes available. With hosting, access returns after Fleet reports readiness. |
| `POST /api/v1/admin/users/:id/momo-workspace/revoke` | Withdraw pilot access, block new workspace and model requests, and ask Fleet to stop the service. Data is retained; restoration requires granting access again and resuming. |

Send `{}` for each admin POST. OmniFlow records the access block before it calls Fleet, so a late start cannot undo a suspension or start the paid term. It retries failed stops in the background. Use **Check runtime** to confirm a stop after an uncertain response. Previously issued workspace sessions remain invalid after resuming. Operator suspension remains in place even if a payment settles. Use the [hosting ledger](MOMO_HOSTING_BILLING.md) to confirm billing state.

Disabling or deleting an account also invalidates its MoMo sign-in codes and sessions and schedules a stop for its personal workspace. Re-enabling the account keeps the suspension in place until an operator resumes the same workspace. In an organization, an account stop affects that member's access; other members can continue using the shared workspace.

## Dashboard and Fleet API

The dashboard reads `GET /api/v1/momo/workspace` with the normal panel JWT. An account without pilot access sees `data: {"enabled":false}`; an admitted account also sees its workspace status, hosting state, and any pending or elapsed trial that has not been replaced by paid hosting. OmniFlow schedules provisioning when payment settles or an operator grants a trial, and requests a stop when hosting expires or a confirmed refund removes the last active term. The dashboard also offers a manual retry: its button calls `POST /api/v1/momo/workspace` with `{}`. Fleet reuses the same slug and host for recovery, and the browser navigates after receiving a running workspace with a URL.

OmniFlow sends `POST <assigned Fleet origin>/momo/workspace` with that host’s service Bearer token and this JSON body:

```json
{"slug":"m-0123456789abcdef01234567","action":"ensure","model":{"id":"pilot-chat","name":"model-name","key":"<workspace-chat-key>"}}
```

Fleet actions are `ensure`, `status`, `suspend` and `resume`. Only `ensure` and `resume` carry `model`, and Fleet supplies that configuration only to the corresponding workspace server. OmniFlow does not forward panel JWTs, cookies, customer account IDs, browser IPs or browser headers. The HTTP client has a 90-second deadline and rejects redirects. Fleet returns HTTP 200 with `{"reused":true,"workspace":{"slug":"…","url":"…","status":"running"}}`. The returned slug must match the request and the URL must be exactly `https://<slug>.<workspace_domain>` for the assigned host. Fleet statuses are `provisioning`, `running`, `suspended` and `error`; a 404 on lookup, stop or resume means Fleet has no such workspace. `ensure` must be idempotent for the same slug, including when OmniFlow retries a request after losing the response.

The workspace chat key is for `POST /v1/chat/completions` only. Send it as Bearer authorization with the assigned catalog option in `X-Aino-Model-ID` and a valid operation identifier in `X-Aino-Operation-ID`. OmniFlow checks the workspace, current hosting and assigned model at request time, then uses the existing managed payment and usage path. Keep the key out of browser code, request logs and customer settings.

## Browser sign-in handoff

All three OmniFlow session endpoints use JSON with the usual `{code, message, data}` envelope. A successful reply has `code: 0`. Treat any other HTTP or application result as unauthenticated.

1. The workspace starts sign-in with a random `state`, keeps it and the PKCE verifier locally for the browser, and opens the OmniFlow route `/momo/authorize?workspace=<slug>&state=<state>&code_challenge=<S256-challenge>`. Use a normal panel login with a live refresh family. The panel returns to the original request after signing in and asks the customer to continue.
2. The panel sends `POST /api/v1/momo/session/authorize` with panel Bearer authorization and `{workspace,state,code_challenge}`. It gets `data.callback`, a URL on the assigned host’s workspace domain: `https://<slug>.<workspace_domain>/api/auth/momo/callback?code=…&state=…`. If the host is missing or its configured workspace domain has changed, OmniFlow returns an error before issuing a code. The code expires within two minutes. No panel token is sent in the callback.
3. The workspace validates the returned state and sends `POST /api/v1/momo/session/exchange` with `{workspace,code,code_verifier}`. The code is consumed atomically. `data` contains `account_id` as a decimal string, `session` as an opaque Bearer credential, and `expires_at` as Unix seconds. Its validity is capped at 12 hours and by the original refresh family and hosting term. Keep the OmniFlow session credential on the workspace server.
4. The workspace sends `POST /api/v1/momo/session/check` with `{workspace}` and that session Bearer to verify access. The endpoint checks the current OmniFlow account and token version, parent refresh family, workspace access version, and hosting state. 401 or 403 denies access. A timeout, 404, 429, or server failure also denies access until verification succeeds.

The state, S256 challenge, and issued code and session are 32 bytes encoded as 43 unpadded base64url characters. Only digests of issued codes and sessions are stored in OmniFlow.

## Verify in isolation

Use disposable PostgreSQL and Redis, two loopback Fleet origins and a fresh browser profile. Run `CI=true go -C backend test -tags=integration ./internal/repository -run '^TestMomo(Workspace|Session|Organization)' -count=1` for workspace binding, paid and trial lifecycle, concurrent placement, loss of a Fleet reply, same-host recovery, and session invalidation. Check the customer dashboard and login confirmation through the real Vue routes with simulated upstream responses.

### Capacity burst rehearsal

To repeat the Fleet burst check with disposable PostgreSQL and Redis:

```sh
CI=true go -C backend test -v -tags=integration ./internal/repository -run '^TestMomoWorkspaceFleetCapacityBurst$' -count=3
```

Each run releases 80 open requests at once: two requests per customer across two OmniFlow service instances, with a paid term already prepared for each of the 40 customers. OmniFlow is configured for 12 and 18 placements on the two simulated Fleet hosts. On November 20, 2026, each of three runs opened 30 distinct workspaces, reused them on 30 retry requests, and returned 20 capacity responses for the remaining 10 customers. Their paid terms stayed pending; successful customers got one 14-day term each, with no duplicate workspace or ledger entry.

The observed service-call p50 was 121–165 ms and p95 was 185–280 ms across the three runs on a local Apple Silicon machine with Docker Desktop, PostgreSQL 18.1 and Redis 8.4. These timings cover OmniFlow placement and activation against loopback stand-ins; measure provisioning and capacity separately on the intended Fleet hosts.

A network-disabled Linux container can exercise real Unix account creation, UID/GID transitions, private homes and recovery with service substitutes. Run the Linux procedure above on disposable hosts to exercise real systemd, nftables, Caddy, health checks, storage limits, and data recovery. Local fixtures do not exercise production DNS, payment merchants or paid models.
