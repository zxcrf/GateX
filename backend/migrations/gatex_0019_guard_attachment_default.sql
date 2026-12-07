-- GateX: narrow the default attachment config to multimodal passthrough only.
--
-- gatex_0017 seeded the default with Office and spreadsheet formats
-- (.docx / .xlsx / .xls / .csv and their vnd.* MIME types). Those never reach
-- the gateway as a binary attachment: an agent converts them to text before it
-- sends, so they arrive as prompt text and are the text rules' business.
-- Listing them here flagged requests the gateway never forwarded as an
-- attachment, and told the operator the guard inspects files it never sees.
--
-- The default now covers only what the model protocols accept as a binary
-- passthrough: images, native PDF and audio.
--
-- This is a new file rather than an edit to gatex_0017 because the runner pins
-- every applied migration by SHA-256: editing an applied file refuses to start
-- on each database that already ran it.
--
-- Both statements are idempotent. The UPDATE only rewrites the row while it
-- still holds the exact value gatex_0017 inserted, so an administrator's own
-- attachment config is never overwritten by a re-run.

ALTER TABLE gatex_guard_policy
  ALTER COLUMN attachment_config SET DEFAULT '{
    "mime_prefixes": ["image/", "application/pdf", "audio/"],
    "extensions": [".pdf", ".png", ".jpg", ".jpeg", ".webp", ".wav", ".mp3"],
    "action": "hard_filter",
    "data_level": 5
  }'::jsonb;

UPDATE gatex_guard_policy
   SET attachment_config = '{
     "mime_prefixes": ["image/", "application/pdf", "audio/"],
     "extensions": [".pdf", ".png", ".jpg", ".jpeg", ".webp", ".wav", ".mp3"],
     "action": "hard_filter",
     "data_level": 5
   }'::jsonb
 WHERE id = 1
   AND attachment_config = '{
     "mime_prefixes": ["image/", "application/pdf", "application/vnd.ms-excel", "application/vnd.openxmlformats-officedocument"],
     "extensions": [".pdf", ".xlsx", ".xls", ".docx", ".csv", ".png", ".jpg", ".jpeg"],
     "action": "hard_filter",
     "data_level": 5
   }'::jsonb;
