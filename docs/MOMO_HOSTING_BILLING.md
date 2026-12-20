# MoMo hosting billing

MoMo hosting is a prepaid term for one personal workspace. Model usage stays on the existing gateway wallet and usage ledger. Hosting purchases and refunds never change a wallet balance or a model subscription.

## Catalog and checkout

The catalog starts empty. Apply the workspace, billing and lifecycle migrations before configuring the pilot. Enable payment checkout and configure Alipay or WeChat Pay for CNY payments by QR code or browser. Hosting checkout excludes WeChat JSAPI, Stripe and other payment methods. Enable refunds on the provider instance if operators will issue them. Admit the customer through the MoMo workspace controls. Admitted accounts can start hosting checkout while their workspace is stopped for billing. Operator suspension blocks new checkout until an operator restores access. An already started order can still be recovered and settled.

Publish a plan under **Admin → Payment Plans → MoMo Hosting**. Start with one plan code, a CNY price in fen, and a fixed term in days. Publishing a new version retires the previous version of that code. Retirement stops new orders for that version without changing any existing order. Customers buy or renew from `/purchase?tab=hosting` and can see their hosting state and ledger there. The order records the price, currency, plan name, version and term along with one workspace, a 100% CPU quota (one core), 1 GiB of RAM, 4 GiB of storage, and a 30-day window after stop to request a manual data export from support. The catalog shows these fixed terms, and past purchases read them from their order snapshots.

Fleet enforces the runtime limits independently. For this offer, use the Fleet agent defaults (`MOMO_FLEET_CPU_QUOTA=100` and `MOMO_FLEET_MEMORY=1G`) and the MoMo 4 GiB disk quota on the tenant filesystem. Confirm those limits on a disposable Linux host before accepting payments. Changing the Fleet profile does not change the terms recorded on an order.

`GET /api/v1/payment/momo-hosting` returns the current account's catalog, entitlement and ledger. Create the order through `POST /api/v1/payment/orders` with `order_type: "momo_hosting"`, the catalog version's `plan_id`, `payment_type` and a UUID `client_order_id`. Omit the amount and wallet quote; checkout uses the published price. Recovery uses the same UUID and checkout inputs. The verified payment must match the original merchant and exact amount.

## Terms and support

Operators can grant one personal hosting trial from **Admin → Users → More → MoMo workspace** when `MOMO_TRIAL_DAYS` is enabled. The trial starts on Fleet readiness and expires after the configured number of 24-hour days. It creates no payment order or hosting ledger entry and provides no model credits. A customer who buys hosting keeps the same workspace. Operator suspension takes precedence over the trial or paid term.

A verified payment records one purchase per order in the hosting ledger. OmniFlow schedules provisioning when a purchase is recorded. The first term remains `pending_activation` until Fleet reports the workspace ready. If startup fails, OmniFlow retries on the same workspace without using up the term. A renewal during an active term extends the current expiration. A purchase after expiry restores the same workspace and starts the new term after Fleet reports it ready. A payment that settles while an operator has suspended access does not lift the suspension. Terms use 24-hour days.

Support can filter **Admin → Payment Orders** by MoMo Hosting and use the user ID under **Payment Plans → MoMo Hosting** to look up the entitlement and ledger. The payment order ID joins the two views. The corresponding API is `GET /api/v1/admin/payment/momo-hosting?user_id=<id>`. Both ledger views accept `before_id` for pagination.

Issue hosting refunds in full from the original payment order. The ledger keeps the purchased term while a refund is pending and removes it after the provider confirms success. OmniFlow records the original attempt before sending it. For direct Alipay and WeChat Pay, **Query refund status** checks that attempt. If the reply was lost on EasyPay, find the original refund in the EasyPay merchant portal. Check that the merchant account, merchant order, payment trade and full CNY amount match, and that the portal shows the refund as successful. Sign in as an administrator and use **Record refund confirmation** on the pending order. Enter the amount shown by the merchant, a receipt reference and a verification note without credentials or customer details. The order audit identifies the administrator and records this evidence. The action closes the original refund in OmniFlow without contacting the merchant. If the merchant cannot confirm success, leave the order pending and contact support.

When no active term remains after an expiration or confirmed refund, OmniFlow denies access and queues a Fleet stop, with retries if Fleet is unavailable. A confirmed refund invalidates earlier workspace sessions, even if the customer purchases again before the stop runs. The last reported Fleet state is visible under **Admin → Users → More → MoMo workspace**. Customers have 30 days after the workspace stops to request a manual data export from support. This window is separate from the paid term and does not determine refund eligibility. Keep the workspace data available throughout the window; the recorded terms do not run an export or schedule deletion. Verify stop, data retention, export and recovery on a disposable Linux workspace before accepting customer payments.

## Isolated verification

```sh
CI=true go -C backend test -tags=integration ./internal/service -run '^TestMomoHosting(PurchaseActivationRenewalAndRefund|AdminConfirmsOriginalEasyPayRefund)$' -count=1
```

These tests use disposable PostgreSQL and a loopback merchant. They cover signed callbacks, snapshot pricing and terms, activation, renewals and refunds. The EasyPay fixture accepts the original refund and drops its response. After a service restart, the test checks that only a signed-in administrator can confirm the full refund with matching evidence, that repeat confirmation cannot write twice, and that the ledger and workspace access update exactly once. For the UI, run the focused purchase, result, refund and locale tests with `pnpm --dir frontend test:run`, including `src/views/admin/orders/__tests__/AdminOrdersView.refund-confirm.spec.ts`, then run `pnpm --dir frontend build`. Use test accounts and simulated payment responses for browser checks.

## Organization model budget

The organization has its own wallet and a USD cap for each UTC calendar month. Set both before admitting traffic; the cap is not a credit grant. Before sending a chat to the provider, OmniFlow quotes the request and holds that amount from the organization wallet. For self-contained chat without an output limit it supplies a 4,096-token limit. If the gateway cannot verify a cost bound, it rejects the request without calling the provider. It never falls back to a member's wallet or model subscription.

An outstanding hold counts toward the month when the request was admitted. After settlement, only the amount charged counts. Released holds stop counting, and work with an uncertain provider outcome stays held for reconciliation. An existing hold stays in its original month even if settlement occurs later. `MOMO_MONTHLY_BUDGET_EXCEEDED` means the new hold will not fit; `FUNDING_UNAVAILABLE` can mean the organization wallet cannot cover it. Check the funding record for the original request before retrying a request whose result was lost. A replay with the same operation ID does not send another provider request or charge the wallet again.

The dashboard shows the current UTC month, limit, settled charges and outstanding holds to owners and finance members only. An in-app warning appears when settled charges plus holds reach 80% of the budget. At or above 100%, the panel shows that new model requests will be refused. Released holds can clear the warning; the display refreshes every 30 seconds. No email is sent.

Run `go -C backend test -tags=integration ./internal/repository -run '^TestMomoBudget' -count=1` to verify the budget in disposable PostgreSQL and Redis. The gateway test issues a workspace credential, runs the production authorization and settlement path, and sends an admitted chat only to a loopback provider. It checks that billing history and the finance CSV show the same operation and settled amount, then checks the output limit, duplicate operation, inability to verify request cost, budget exhaustion, insufficient balance, suspension and contract expiry. These checks do not exercise stopping a running provider stream or restoring retained workspace data.

To check the MoMo runtime against the gateway, use Docker, Node.js 24, and a separate MoMo source checkout with its dependencies installed:

```sh
CI=true MOMO_CHECKOUT=/absolute/path/to/MoMo-bot go -C backend test -tags=integration ./internal/repository -run '^TestMomoBudgetRuntimeSettlesOrganizationCharge$' -count=1 -v
```

This test starts the MoMo OSS HTTP server in a temporary home and uses the real OmniFlow session handlers to authorize a synthetic organization member and exchange the PKCE code. It posts a chat message to `/api/bots/:id/messages`, expects HTTP `202`, and reads the saved reply. The OmniFlow gateway makes one streamed request to a loopback provider with a 4,096-token output cap. The usage record, organization ledger and finance CSV agree on a single `$0.00005000` charge, and the member wallet stays unchanged. This test drives sign-in and chat over HTTP. The [delivery guide](MOMO_SAAS_DELIVERY.md#重跑核心验收) also gives the opt-in Chrome test that uses both built frontends, a real password sign-in and the same gateway and ledger.
