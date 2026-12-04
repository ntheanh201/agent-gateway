-- AAP §13: the first result of a write request sent with an Idempotency-Key.
-- status IS NULL while the first request is still running.

CREATE TABLE public.idempotency_keys (
    scope text NOT NULL, -- who the key belongs to (the agent id)
    key text NOT NULL,
    claim text NOT NULL, -- the attempt that owns the row
    method text NOT NULL,
    path text NOT NULL,
    act_for text NOT NULL DEFAULT '',
    body_sha256 text NOT NULL,
    status int,
    headers jsonb,
    body bytea,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (scope, key)
);

CREATE INDEX idempotency_keys_expires_idx ON public.idempotency_keys (expires_at);
