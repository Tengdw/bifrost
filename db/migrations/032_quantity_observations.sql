CREATE TABLE bifrost.quantity_observations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    observation_id uuid NOT NULL,
    account_id uuid NOT NULL,
    provider text NOT NULL,
    wallet text NOT NULL,
    target_at timestamptz NOT NULL,
    started_at timestamptz,
    observed_at timestamptz,
    finished_at timestamptz,
    state text NOT NULL CHECK (state IN ('complete', 'partial', 'failed', 'interrupted')),
    reason text NOT NULL,
    facts jsonb,
    UNIQUE (account_id, provider, wallet, observation_id),
    CHECK (state <> 'complete' OR observed_at IS NOT NULL),
    CHECK (state = 'complete' OR facts IS NULL)
);

CREATE INDEX quantity_latest_attempt ON bifrost.quantity_observations
    (account_id, provider, wallet, target_at DESC, (coalesce(observed_at, finished_at, started_at, target_at)) DESC, id DESC);
CREATE INDEX quantity_latest_confirmation ON bifrost.quantity_observations
    (account_id, provider, wallet, target_at DESC, observed_at DESC, id DESC)
    WHERE state = 'complete';

CREATE TABLE bifrost.quantity_versions (
    account_id uuid NOT NULL,
    provider text NOT NULL,
    wallet text NOT NULL,
    holding_identity jsonb NOT NULL,
    observation_seq bigint NOT NULL,
    quantity numeric NOT NULL,
    present boolean NOT NULL,
    PRIMARY KEY (account_id, provider, wallet, holding_identity, observation_seq),
    CHECK (present OR quantity = 0)
);
