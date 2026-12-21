-- Warnings collected while an import runs: folders or individual messages the
-- remote server refused that did not stop the job. The import continues past
-- them, so this list is the only trace left for the user to see what was
-- skipped and why.

ALTER TABLE imap_import_jobs ADD COLUMN warnings text[] NOT NULL DEFAULT '{}';