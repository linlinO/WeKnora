UPDATE im_channels SET session_mode = 'user' WHERE session_mode = 'group';
ALTER TABLE im_channels DROP CONSTRAINT IF EXISTS chk_im_channels_session_mode;
ALTER TABLE im_channels ADD CONSTRAINT chk_im_channels_session_mode
    CHECK (session_mode IN ('user', 'thread'));
