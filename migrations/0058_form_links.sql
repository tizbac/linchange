-- linchange 0058: form links ("runs").
--
-- A form no longer owns a single output file. Instead the owner creates
-- links, each one a collection point with its own audience ("anyone" may
-- answer anonymously behind a captcha, "internal" only signed-in users) and
-- its own target CSV or XLSX file in Files. Every response records the link
-- that collected it and is written to that link's target file.
--
-- Existing forms keep working: each one becomes exactly one link carrying its
-- old public token (or a fresh one), its old audience and its old output
-- file, and every response recorded so far is attributed to that link, so
-- old URLs and existing spreadsheets stay valid.

CREATE TABLE form_links (
    id               bigserial   PRIMARY KEY,
    form_id          bigint      NOT NULL REFERENCES forms (id) ON DELETE CASCADE,
    token            text        NOT NULL UNIQUE,
    label            text        NOT NULL DEFAULT '',
    audience         text        NOT NULL DEFAULT 'anyone',
    target_folder_id bigint      NOT NULL,
    target_file_id   bigint      NOT NULL DEFAULT 0,
    target_name      text        NOT NULL,
    format           text        NOT NULL,
    created_by       citext      NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT form_links_audience_check CHECK (audience IN ('anyone', 'internal')),
    CONSTRAINT form_links_format_check CHECK (format IN ('csv', 'xlsx'))
);

CREATE INDEX form_links_form_idx ON form_links (form_id, id);

ALTER TABLE form_submissions
    ADD COLUMN link_id bigint REFERENCES form_links (id) ON DELETE SET NULL;

-- One migrated link per form: the old public link when the form was public,
-- an internal one otherwise. The token is carried over so published URLs keep
-- resolving (every form has one; the column was NOT NULL UNIQUE).
INSERT INTO form_links (form_id, token, label, audience, target_folder_id, target_name, format, created_by)
SELECT f.id, f.public_token, '',
       CASE WHEN f.public_enabled THEN 'anyone' ELSE 'internal' END,
       f.target_folder_id, f.output_name, f.format, f.owner
FROM forms f;

UPDATE form_submissions s
SET link_id = (SELECT min(l.id) FROM form_links l WHERE l.form_id = s.form_id)
WHERE s.link_id IS NULL;

CREATE INDEX form_submissions_link_idx ON form_submissions (form_id, link_id, id);

-- The per-form output settings are gone; links carry them now.
ALTER TABLE forms
    DROP COLUMN public_token,
    DROP COLUMN target_folder_id,
    DROP COLUMN output_file_id,
    DROP COLUMN output_name,
    DROP COLUMN format,
    DROP COLUMN public_enabled;
