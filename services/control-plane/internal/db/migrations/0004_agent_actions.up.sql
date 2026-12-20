-- Agent actions (0.4): the operator sync channel, managed API tokens
-- and proposals.

-- ─── Policy mirror: reported by each cluster's operator ─────────────────
-- Until now nothing wrote this table. The operator reports the policies
-- it sees under the cluster name it was installed with (CLUSTER_ID),
-- which need not be a registered cluster, so rows are keyed by that
-- text reference. armed_intent carries an arm/disarm request from the
-- control plane to the operator; `armed` is what the operator observed.
ALTER TABLE policies ADD COLUMN IF NOT EXISTS cluster_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE policies ALTER COLUMN cluster_id DROP NOT NULL;
ALTER TABLE policies ADD COLUMN IF NOT EXISTS observed_at TIMESTAMPTZ;
ALTER TABLE policies ADD COLUMN IF NOT EXISTS armed_intent BOOLEAN;
ALTER TABLE policies ADD COLUMN IF NOT EXISTS armed_intent_by TEXT NOT NULL DEFAULT '';
ALTER TABLE policies ADD COLUMN IF NOT EXISTS armed_intent_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE policies ADD COLUMN IF NOT EXISTS armed_intent_at TIMESTAMPTZ;
CREATE UNIQUE INDEX IF NOT EXISTS policies_ref_idx
  ON policies (cluster_ref, kind, namespace, name) WHERE cluster_ref <> '';

-- ─── API tokens ─────────────────────────────────────────────────────────
-- Only the SHA-256 of a token is stored. Scopes narrow agent tokens.
CREATE TABLE IF NOT EXISTS api_tokens (
  id           UUID        PRIMARY KEY DEFAULT uuid_generate_v4(),
  name         TEXT        NOT NULL,
  role         TEXT        NOT NULL CHECK (role IN ('agent','viewer','member','auditor','admin')),
  token_hash   TEXT        NOT NULL UNIQUE,
  clusters     JSONB       NOT NULL DEFAULT '[]'::jsonb,
  namespaces   JSONB       NOT NULL DEFAULT '[]'::jsonb,
  kinds        JSONB       NOT NULL DEFAULT '[]'::jsonb,
  created_by   TEXT        NOT NULL DEFAULT '',
  created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  expires_at   TIMESTAMPTZ,
  revoked_at   TIMESTAMPTZ,
  last_used_at TIMESTAMPTZ
);
-- A name identifies an agent in the audit log: one live token per name.
CREATE UNIQUE INDEX IF NOT EXISTS api_tokens_name_idx ON api_tokens (name) WHERE revoked_at IS NULL;

-- ─── Proposals ──────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS proposals (
  id               UUID        PRIMARY KEY DEFAULT uuid_generate_v4(),
  cluster          TEXT        NOT NULL DEFAULT '',
  kind             TEXT        NOT NULL,
  target           TEXT        NOT NULL,
  params           JSONB       NOT NULL DEFAULT '{}'::jsonb,
  rationale        TEXT        NOT NULL DEFAULT '',
  evidence         JSONB       NOT NULL DEFAULT '[]'::jsonb,
  changes          JSONB       NOT NULL DEFAULT '[]'::jsonb,
  summary          TEXT        NOT NULL DEFAULT '',
  expected_monthly_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
  risk             TEXT        NOT NULL DEFAULT 'low',
  state            TEXT        NOT NULL DEFAULT 'proposed' CHECK (state IN
                     ('proposed','approved','applying','applied','failed','rejected','withdrawn','expired')),
  created_by       TEXT        NOT NULL DEFAULT '',
  created_by_role  TEXT        NOT NULL DEFAULT '',
  created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  expires_at       TIMESTAMPTZ NOT NULL,
  decided_by       TEXT        NOT NULL DEFAULT '',
  decided_via      TEXT        NOT NULL DEFAULT '',
  decided_at       TIMESTAMPTZ,
  decision_reason  TEXT        NOT NULL DEFAULT '',
  applied_at       TIMESTAMPTZ,
  result           TEXT        NOT NULL DEFAULT '',
  change_ids       JSONB       NOT NULL DEFAULT '[]'::jsonb,
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS proposals_state_idx   ON proposals (state, created_at DESC);
CREATE INDEX IF NOT EXISTS proposals_cluster_idx ON proposals (cluster, state);
CREATE INDEX IF NOT EXISTS proposals_author_idx  ON proposals (created_by, created_at DESC);
-- One open proposal per change.
CREATE UNIQUE INDEX IF NOT EXISTS proposals_open_idx ON proposals (cluster, kind, target)
  WHERE state IN ('proposed','approved','applying');
DROP TRIGGER IF EXISTS proposals_touch ON proposals;
CREATE TRIGGER proposals_touch BEFORE UPDATE ON proposals
  FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
