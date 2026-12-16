-- Allow 'group' session_mode on im_channels for shared per-group IM sessions.
ALTER TABLE im_channels DROP CONSTRAINT IF EXISTS chk_im_channels_session_mode;
ALTER TABLE im_channels ADD CONSTRAINT chk_im_channels_session_mode
    CHECK (session_mode IN ('user', 'thread', 'group'));
