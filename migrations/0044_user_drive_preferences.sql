-- linchange 0044: the document drive's click behaviour is an account preference.
--
-- When drive_click_select is false, a single click opens a folder or file,
-- matching a desktop file manager. When it is true, a single click selects and
-- a double click opens; Ctrl-click adds to the selection and Shift-click
-- extends the selection from an anchor. The setting belongs to the account so
-- the Files page can apply it on every browser the user signs in to.

ALTER TABLE users
    ADD COLUMN drive_click_select boolean NOT NULL DEFAULT false;
