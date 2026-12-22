-- linchange 0048: the composer's autocomplete cache.
--
-- The cache is the addresses an account has seen across its own mail, with
-- how often: the composer offers the people it writes to most first. It is a
-- cache of a fact that lives in the message address rows, so this migration
-- backfills it once from those rows and every path that files a message
-- updates it as it goes. A cache that drifts mis-ranks suggestions; it never
-- invents an address the account has not already exchanged mail with.

CREATE TABLE address_cache (
    owner        citext      NOT NULL REFERENCES users (address) ON DELETE CASCADE,
    address      citext      NOT NULL,
    display_name text        NOT NULL DEFAULT '',
    -- Times the address appeared outside the From header of the Sent folder:
    -- the ranking the composer asks for, most-used-in-sent first.
    sent_count   integer     NOT NULL DEFAULT 0,
    -- Times the address appeared in any header of any of the owner's mail.
    total_count  integer     NOT NULL DEFAULT 0,
    last_used_at timestamptz,
    PRIMARY KEY (owner, address),
    CONSTRAINT address_cache_counts_non_negative CHECK (sent_count >= 0 AND total_count >= 0)
);

CREATE INDEX address_cache_owner_usage_idx
    ON address_cache (owner, sent_count DESC, total_count DESC);

-- The one-time backfill. The owner's own address is left out: it is not a
-- suggestion. The display name is the first non-empty one the messages carry,
-- which is as good an answer as any for a name the sender chose.
INSERT INTO address_cache (owner, address, display_name, sent_count, total_count, last_used_at)
SELECT b.owner,
       lower(a.address),
       COALESCE((array_agg(a.display_name ORDER BY a.header_name, a.position)
                 FILTER (WHERE btrim(a.display_name) <> ''))[1], ''),
       count(*) FILTER (WHERE (b.special_use = '\Sent' OR b.name = 'Sent')
                        AND lower(a.header_name) <> 'from')::integer,
       count(*)::integer,
       max(m.internal_date)
FROM message_addresses a
JOIN messages m  ON m.id = a.message_id
JOIN mailboxes b ON b.id = m.mailbox_id
WHERE btrim(a.address) <> ''
  AND lower(a.address) <> lower(b.owner)
GROUP BY b.owner, lower(a.address);