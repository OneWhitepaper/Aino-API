BEGIN;

INSERT INTO users(email, password_hash, balance, frozen_balance)
VALUES ('upgrade-owner@example.test', 'fixture', 37.5, 1.5) RETURNING id AS owner_id \gset
INSERT INTO users(email, password_hash, balance, status)
VALUES ('upgrade-member@example.test', 'fixture', 18.25, 'active') RETURNING id AS member_id \gset
INSERT INTO users(email, password_hash, balance, status)
VALUES ('upgrade-disabled@example.test', 'fixture', 21.1, 'disabled');

INSERT INTO groups(name, platform, subscription_type)
VALUES ('Upgrade fixture subscription', 'openai', 'subscription') RETURNING id AS group_id \gset
INSERT INTO accounts(name, platform, type)
VALUES ('Upgrade fixture upstream', 'openai', 'apikey') RETURNING id AS account_id \gset

INSERT INTO api_keys(user_id, key, name, group_id)
VALUES (:owner_id, 'fixture-upgrade-ordinary-key', 'Ordinary fixture key', :group_id) RETURNING id AS ordinary_key_id \gset
INSERT INTO api_keys(user_id, key, name, group_id, desktop_managed)
VALUES (:owner_id, 'fixture-upgrade-legacy-key', 'Legacy fixture key', :group_id, TRUE) RETURNING id AS legacy_key_id \gset
INSERT INTO api_keys(user_id, key, name, group_id, desktop_managed, status, deleted_at)
VALUES (:owner_id, 'fixture-upgrade-archived-key', 'Archived legacy fixture key', :group_id, TRUE, 'disabled', NOW());
INSERT INTO api_keys(user_id, key, name, desktop_managed, desktop_credential_type, desktop_device_id,
                     desktop_key_version, key_hash_type, billing_policy)
VALUES (:owner_id, 'sha256:' || repeat('a', 64), 'Device fixture key', TRUE, 'device',
        '00000000-0000-4000-8000-000000000001', 3, 'sha256', 'balance_only');
INSERT INTO desktop_model_credentials(user_id, device_id, connection_grant_id, session_family_id,
                                      token_version, group_id, model_id, api_key_id, expires_at)
VALUES (:owner_id, 'upgrade-fixture-device', 'fixture-grant', 'fixture-family', 0,
        :group_id, 'fixture-model', :legacy_key_id, NOW() + INTERVAL '1 hour');

INSERT INTO auth_identities(user_id, provider_type, provider_key, provider_subject, verified_at)
VALUES (:owner_id, 'phone', 'phone', '+8613900000097', NOW());
INSERT INTO user_subscriptions(user_id, group_id, starts_at, expires_at, daily_usage_usd)
VALUES (:owner_id, :group_id, NOW(), NOW() + INTERVAL '30 days', 1.25);
INSERT INTO payment_orders(user_id, amount, pay_amount, out_trade_no, order_type, status,
                           expires_at, client_order_id, creation_state)
VALUES (:owner_id, 20, 20, 'fixture-upgrade-balance-payment', 'balance', 'COMPLETED',
        NOW() + INTERVAL '1 day', '00000000-0000-4000-8000-000000000002', 'complete'),
       (:owner_id, 29, 29, 'fixture-upgrade-subscription-payment', 'subscription', 'COMPLETED',
        NOW() + INTERVAL '1 day', '00000000-0000-4000-8000-000000000003', 'complete');
INSERT INTO usage_logs(user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens, actual_cost)
VALUES (:owner_id, :ordinary_key_id, :account_id, 'fixture-upgrade-usage', 'fixture-model', 400, 100, 0.005);

INSERT INTO teams(owner_user_id, name, shared_mode)
VALUES (:owner_id, 'Upgrade fixture team', 'balance_only') RETURNING id AS team_id \gset
INSERT INTO team_members(team_id, user_id, spend_limit, spent, reserved)
VALUES (:team_id, :member_id, 10, 0.25, 1.5);
INSERT INTO funding_preferences(user_id, mode, team_id, allow_personal_balance, allow_personal_subscription)
VALUES (:member_id, 'team_only', :team_id, FALSE, FALSE);
INSERT INTO team_funding_reservations(request_id, api_key_id, team_id, member_user_id, payer_user_id,
                                      source, amount, settled_amount, status)
VALUES ('upgrade-fixture-team-usage', :ordinary_key_id, :team_id, :member_id, :owner_id,
        'team_balance', 0.25, 0.25, 'settled') RETURNING id AS reservation_id \gset
INSERT INTO team_funding_ledger(reservation_id, request_id, team_id, user_id, payer_user_id, source, amount)
VALUES (:reservation_id, 'upgrade-fixture-team-usage', :team_id, :member_id, :owner_id, 'team_balance', 0.25);
INSERT INTO personal_funding_reservations(request_id, api_key_id, member_user_id, source, amount)
VALUES ('upgrade-fixture-personal-usage', :ordinary_key_id, :owner_id, 'personal_balance', 1.5);
INSERT INTO settings(key, value) VALUES ('fixture.upgrade', 'retained');

COMMIT;
