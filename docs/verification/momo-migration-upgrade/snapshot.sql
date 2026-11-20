WITH snapshots(name, value) AS (
    SELECT 'users', jsonb_agg(to_jsonb(t) ORDER BY id) FROM users t UNION ALL
    SELECT 'groups', jsonb_agg(to_jsonb(t) ORDER BY id) FROM groups t UNION ALL
    SELECT 'accounts', jsonb_agg(to_jsonb(t) ORDER BY id) FROM accounts t UNION ALL
    SELECT 'api_keys', jsonb_agg(
        CASE WHEN :omit_desktop_app THEN to_jsonb(t) - 'desktop_app' ELSE to_jsonb(t) END ORDER BY id
    ) FROM api_keys t UNION ALL
    SELECT 'desktop_model_credentials', jsonb_agg(to_jsonb(t) ORDER BY id) FROM desktop_model_credentials t UNION ALL
    SELECT 'auth_identities', jsonb_agg(to_jsonb(t) ORDER BY id) FROM auth_identities t UNION ALL
    SELECT 'user_subscriptions', jsonb_agg(to_jsonb(t) ORDER BY id) FROM user_subscriptions t UNION ALL
    SELECT 'payment_orders', jsonb_agg(to_jsonb(t) ORDER BY id) FROM payment_orders t UNION ALL
    SELECT 'usage_logs', jsonb_agg(to_jsonb(t) ORDER BY id) FROM usage_logs t UNION ALL
    SELECT 'teams', jsonb_agg(to_jsonb(t) ORDER BY id) FROM teams t UNION ALL
    SELECT 'team_members', jsonb_agg(to_jsonb(t) ORDER BY team_id, user_id) FROM team_members t UNION ALL
    SELECT 'funding_preferences', jsonb_agg(to_jsonb(t) ORDER BY user_id) FROM funding_preferences t UNION ALL
    SELECT 'team_funding_reservations', jsonb_agg(to_jsonb(t) ORDER BY id) FROM team_funding_reservations t UNION ALL
    SELECT 'team_funding_ledger', jsonb_agg(to_jsonb(t) ORDER BY id) FROM team_funding_ledger t UNION ALL
    SELECT 'personal_funding_reservations', jsonb_agg(to_jsonb(t) ORDER BY id) FROM personal_funding_reservations t UNION ALL
    SELECT 'settings', jsonb_agg(to_jsonb(t) ORDER BY key) FROM settings t
)
SELECT name, coalesce(jsonb_array_length(value), 0),
       encode(sha256(convert_to(coalesce(value, '[]'::jsonb)::text, 'UTF8')), 'hex')
FROM snapshots ORDER BY name;
