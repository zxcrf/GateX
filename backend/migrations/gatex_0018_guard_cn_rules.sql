-- GateX: mainland-China rule pack for the enterprise security guard.
--
-- Seeds 19 rows into gatex_guard_rules (created by gatex_0017): six new builtin
-- Go recognisers and thirteen anchored regex rules for the identifiers and
-- credentials that show up in Chinese enterprise traffic. It only inserts rows:
-- no schema change, no destructive statement, no update of an existing row.
--
-- Three of the nineteen are enabled by default:
--   * uscc_cn      - the 18-character unified social credit code carries a
--                    checksum, so a match is a real company id, not a number
--                    that merely looks like one.
--   * 绝密★ / 机密★ - the classification markers are explicit, hand-typed
--                    prefixes; they cannot appear by accident, and blocking
--                    them does not interfere with an agent writing config.
-- The other sixteen are opt-in (enabled = FALSE) because they can hit
-- legitimate content: webhook URLs and access tokens pasted into a document,
-- internal IPv4 addresses in a deployment snippet, plate numbers in a test
-- fixture. Enabling them by default would mask or block ordinary agent traffic,
-- so an administrator turns them on per tenant.
--
-- Idempotent: both blocks end in a conflict clause that does nothing, against
-- the partial unique indexes of gatex_0017 (detector_code for builtin,
-- (rule_type, pattern) for the rest), so a re-run never overwrites an
-- administrator's later edits to these rows - not the enabled flag, not the
-- action, not the level.
--
-- The regex patterns are PostgreSQL standard-conforming strings: a backslash is
-- literal, so '\s' reaches the engine as the two characters \ and s. Do not
-- rewrite them as E'...' escapes and do not double the backslashes.

-- 1) Six new builtin recognisers (implemented in Go, pattern stays empty).
INSERT INTO gatex_guard_rules
  (rule_type, category, name, detector_code, action, mask_style, data_level, priority, enabled, source)
VALUES
  ('builtin', 'pii',    '统一社会信用代码',         'uscc_cn',      'mask', 'keep_3_4', 3, 15, TRUE,  'builtin'),
  ('builtin', 'secret', 'JWT 令牌',                 'jwt_token',    'warn', 'replace',  6,  5, FALSE, 'builtin'),
  ('builtin', 'secret', '数据库/中间件连接串',      'db_conn_uri',  'warn', 'replace',  6,  5, FALSE, 'builtin'),
  ('builtin', 'infra',  '内网 IPv4 地址',           'internal_ip',  'warn', 'replace',  4, 25, FALSE, 'builtin'),
  ('builtin', 'pii',    '中国大陆车牌号',           'cn_plate',     'mask', 'keep_3_4', 3, 25, FALSE, 'builtin'),
  ('builtin', 'pii',    '中国护照/港澳台通行证',    'cn_travel_id', 'mask', 'replace',  4, 20, FALSE, 'builtin')
ON CONFLICT (detector_code) WHERE rule_type = 'builtin' DO NOTHING;

-- 2) Thirteen anchored regex rules. anchor_prefix is the Aho-Corasick
-- pre-filter: the regex only runs on text that already contains the anchor, so
-- the pack costs almost nothing on traffic that never mentions these vendors.
INSERT INTO gatex_guard_rules
  (rule_type, category, name, pattern, anchor_prefix, match_mode, action, mask_style, mask_replacement, data_level, priority, enabled, source)
VALUES
  ('regex', 'classified', '政企公文-绝密标识',      '绝密★[^\s，。；！？]{1,12}',                                           '绝密★',                                             'auto', 'block', 'replace', '***', 7,  1, TRUE,  'import'),
  ('regex', 'classified', '政企公文-机密标识',      '机密★[^\s，。；！？]{1,12}',                                           '机密★',                                             'auto', 'block', 'replace', '***', 6,  2, TRUE,  'import'),
  ('regex', 'classified', '政企公文-秘密标识',      '秘密★[^\s，。；！？]{1,12}',                                           '秘密★',                                             'auto', 'warn',  'replace', '***', 5,  5, FALSE, 'import'),
  ('regex', 'secret',     '飞书机器人 Webhook',     'open\.feishu\.cn/open-apis/bot/v2/hook/[A-Za-z0-9-]{20,64}',           'open.feishu.cn/open-apis/bot/v2/hook/',             'auto', 'warn',  'replace', '***', 5, 10, FALSE, 'import'),
  ('regex', 'secret',     '钉钉机器人 Webhook',     'oapi\.dingtalk\.com/robot/send\?access_token=[A-Za-z0-9]{32,128}',     'oapi.dingtalk.com/robot/send?access_token=',        'auto', 'warn',  'replace', '***', 5, 10, FALSE, 'import'),
  ('regex', 'secret',     '企业微信机器人 Webhook', 'qyapi\.weixin\.qq\.com/cgi-bin/webhook/send\?key=[A-Za-z0-9-]{20,64}', 'qyapi.weixin.qq.com/cgi-bin/webhook/send?key=',     'auto', 'warn',  'replace', '***', 5, 10, FALSE, 'import'),
  ('regex', 'secret',     '火山引擎 AccessKey',     '\bAKLT[A-Za-z0-9_-]{32,64}\b',                                        'AKLT',                                              'auto', 'warn',  'replace', '***', 6, 10, FALSE, 'import'),
  ('regex', 'secret',     '百度智能云 AccessKey',   '\bALTAK-[A-Za-z0-9]{21}\b',                                           'ALTAK-',                                            'auto', 'warn',  'replace', '***', 6, 10, FALSE, 'import'),
  ('regex', 'secret',     'HuggingFace Token',      '\bhf_[A-Za-z0-9]{30,64}\b',                                           'hf_',                                               'auto', 'warn',  'replace', '***', 6, 10, FALSE, 'import'),
  ('regex', 'secret',     'NPM 访问令牌',           '\bnpm_[A-Za-z0-9]{30,64}\b',                                          'npm_',                                              'auto', 'warn',  'replace', '***', 6, 10, FALSE, 'import'),
  ('regex', 'secret',     'PyPI API 令牌',          '\bpypi-[A-Za-z0-9_-]{40,200}\b',                                      'pypi-',                                             'auto', 'warn',  'replace', '***', 6, 10, FALSE, 'import'),
  ('regex', 'secret',     'HTTP Bearer 鉴权头',     'Authorization:\s*Bearer\s+[A-Za-z0-9._-]{20,512}',                    'Authorization: Bearer ',                            'auto', 'warn',  'replace', '***', 5, 15, FALSE, 'import'),
  ('regex', 'secret',     'HTTP Basic 鉴权头',      'Authorization:\s*Basic\s+[A-Za-z0-9+/=]{16,256}',                     'Authorization: Basic ',                             'auto', 'warn',  'replace', '***', 5, 15, FALSE, 'import')
ON CONFLICT (rule_type, pattern) WHERE rule_type <> 'builtin' DO NOTHING;
