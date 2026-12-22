-- linchange 0053: the AI proxy's allowed destinations.
--
-- The assistant's personal mode keeps its settings in the browser and asks
-- this server to forward each completion to the endpoint the user configured.
-- That makes the server an HTTP client to an address its users name, which is
-- the shape of an SSRF problem, and this table is the deployment's answer:
-- only these hosts and networks may be reached. The major AI providers are
-- allowed out of the box; an administrator adds the self-hosted endpoints
-- their users run. The loopback and link-local addresses stay unreachable
-- whatever the table says — the server's own machine and the cloud metadata
-- addresses are not destinations the proxy serves.

CREATE TABLE ai_proxy_hosts (
    id         bigserial   PRIMARY KEY,
    -- A hostname (exact, case-insensitive) or a CIDR block. Nothing else:
    -- a port, a path or a scheme would not name an address.
    entry      text        NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- The major providers, allowed by default. The migration runs once: an
-- administrator who removes one of these has said so deliberately.
INSERT INTO ai_proxy_hosts (entry) VALUES
    ('api.openai.com'),
    ('api.anthropic.com'),
    ('generativelanguage.googleapis.com'),
    ('api.mistral.ai')
ON CONFLICT (entry) DO NOTHING;