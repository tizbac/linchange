-- linchange 0057: sections and conditional form fields.
--
-- Sections are form fields of type "section" that render as headings and
-- produce no data column. A regular field may carry a condition pointing at
-- another field (a checkbox or choice field): it is shown and validated only
-- when that field is checked or has the configured selection.

ALTER TABLE form_fields ADD COLUMN IF NOT EXISTS condition jsonb;
