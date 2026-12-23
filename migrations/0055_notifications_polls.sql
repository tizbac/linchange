-- linchange 0055: application notifications and polls.
--
-- Notifications are per-user, durable and deletable rows shown by the header
-- bell and the notifications page. Inbound mail and poll invitations create
-- them.
--
-- Polls belong to an organization, have one or more runs and are shared with
-- local users or organization groups. Every voter may vote once per run. A
-- regular poll stores which options the voter picked; an anonymous poll only
-- records that the voter participated and increments option counters, so the
-- voter's choice is never stored.

CREATE TABLE notifications (
    id         bigserial   PRIMARY KEY,
    owner      citext      NOT NULL REFERENCES users (address) ON DELETE CASCADE,
    kind       text        NOT NULL DEFAULT 'general',
    title      text        NOT NULL,
    body       text        NOT NULL DEFAULT '',
    link       text        NOT NULL DEFAULT '',
    read_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX notifications_owner_idx ON notifications (owner, created_at DESC);
CREATE INDEX notifications_unread_idx ON notifications (owner) WHERE read_at IS NULL;

CREATE TABLE polls (
    id             bigserial   PRIMARY KEY,
    owner          citext      NOT NULL REFERENCES users (address) ON DELETE CASCADE,
    workgroup_id   bigint      NOT NULL REFERENCES workgroups (id) ON DELETE CASCADE,
    title          text        NOT NULL,
    description    text        NOT NULL DEFAULT '',
    anonymous      boolean     NOT NULL DEFAULT false,
    allow_multiple boolean     NOT NULL DEFAULT false,
    max_choices    integer     NOT NULL DEFAULT 0,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT polls_max_choices_check CHECK (max_choices >= 0)
);

CREATE INDEX polls_owner_idx ON polls (owner, updated_at DESC);
CREATE INDEX polls_workgroup_idx ON polls (workgroup_id);

CREATE TABLE poll_runs (
    id         bigserial   PRIMARY KEY,
    poll_id    bigint      NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    title      text        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX poll_runs_poll_idx ON poll_runs (poll_id, id);

CREATE TABLE poll_options (
    id          bigserial   PRIMARY KEY,
    run_id      bigint      NOT NULL REFERENCES poll_runs (id) ON DELETE CASCADE,
    label       text        NOT NULL,
    position    integer     NOT NULL DEFAULT 0,
    votes_count integer     NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT poll_options_votes_check CHECK (votes_count >= 0)
);

CREATE INDEX poll_options_run_idx ON poll_options (run_id, position, id);

CREATE TABLE poll_shares (
    id                bigserial   PRIMARY KEY,
    poll_id           bigint      NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    subject_kind      text        NOT NULL,
    subject_address   citext,
    subject_group_id  bigint      REFERENCES workgroup_groups (id) ON DELETE CASCADE,
    created_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT poll_shares_subject CHECK (
        subject_kind IN ('user', 'group')
        AND ((subject_kind = 'user' AND subject_address IS NOT NULL AND subject_group_id IS NULL)
          OR (subject_kind = 'group' AND subject_group_id IS NOT NULL))
    )
);

CREATE UNIQUE INDEX poll_shares_user_idx ON poll_shares (poll_id, subject_address) WHERE subject_kind = 'user';
CREATE UNIQUE INDEX poll_shares_group_idx ON poll_shares (poll_id, subject_group_id) WHERE subject_kind = 'group';
CREATE INDEX poll_shares_poll_idx ON poll_shares (poll_id);

-- One row per (run, voter): the participation record that enforces one vote
-- per organization user per run. It never names options.
CREATE TABLE poll_run_voters (
    run_id     bigint      NOT NULL REFERENCES poll_runs (id) ON DELETE CASCADE,
    voter      citext      NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, voter)
);

-- Regular polls only: which options a voter chose. Anonymous polls never write
-- rows here.
CREATE TABLE poll_votes (
    run_id     bigint      NOT NULL REFERENCES poll_runs (id) ON DELETE CASCADE,
    voter      citext      NOT NULL,
    option_id  bigint      NOT NULL REFERENCES poll_options (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, voter, option_id)
);

CREATE INDEX poll_votes_run_idx ON poll_votes (run_id, voter);
