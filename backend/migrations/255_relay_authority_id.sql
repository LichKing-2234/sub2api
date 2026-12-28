-- Reserved database identity for authority-bound account pool requests.
INSERT INTO settings (key, value)
VALUES ('relay_authority_id', gen_random_uuid()::text)
ON CONFLICT (key) DO NOTHING;
