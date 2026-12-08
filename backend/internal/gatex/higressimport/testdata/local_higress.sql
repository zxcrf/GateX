-- Test data for the Higress import, shaped like the site's data: the schemas
-- `higress` and `maas` with the four tables the default query reads. Only the
-- columns that query uses are known; the rest of the real tables is not here.
-- Every person, phone number and key value is made up.
--
-- It creates the two schemas and fails if they exist, so it cannot overwrite
-- anything. To remove it again: DROP DATABASE higress; DROP DATABASE maas;

CREATE DATABASE higress DEFAULT CHARSET utf8mb4;
CREATE DATABASE maas DEFAULT CHARSET utf8mb4;

CREATE TABLE higress.higress_route_tbl (
  id         VARCHAR(64) PRIMARY KEY,
  model_name VARCHAR(128) NOT NULL,
  deleted    TINYINT NOT NULL DEFAULT 0
);
CREATE TABLE higress.higress_plugin_key_auth (
  id         INT AUTO_INCREMENT PRIMARY KEY,
  h_id       VARCHAR(64) NOT NULL,
  route_id   VARCHAR(64) NOT NULL,
  name       VARCHAR(128) NOT NULL,
  credential VARCHAR(256) NOT NULL,
  deleted    TINYINT NOT NULL DEFAULT 0
);
CREATE TABLE higress.higress_plugin_auth_consumer (
  id        INT AUTO_INCREMENT PRIMARY KEY,
  h_id      VARCHAR(64) NOT NULL,
  name      VARCHAR(128) NOT NULL,
  app_name  VARCHAR(128),
  user_name VARCHAR(128),
  is_admin  TINYINT NOT NULL DEFAULT 0,
  deleted   TINYINT NOT NULL DEFAULT 0
);
CREATE TABLE maas.external_apikey_user_relation (
  id           INT AUTO_INCREMENT PRIMARY KEY,
  apikey_name  VARCHAR(128) NOT NULL,
  user_name    VARCHAR(128),
  phone_number VARCHAR(32),
  deleted      TINYINT NOT NULL DEFAULT 0
);

INSERT INTO higress.higress_route_tbl (id, model_name, deleted) VALUES
  ('34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b', 0),
  ('7c1e0f52-1b3a-4c55-9a10-0d2f6b7e8a91', 'minimax-m25', 0),
  ('b2d94c07-5e61-4f0a-8c3d-91a7e4f20c15', 'deepseek-v3', 0),
  ('00000000-0000-0000-0000-00000000dead', 'qwen25-old',  1);

-- name is the consumer; on the site it is "<model>-<app>", one consumer per person and model.
INSERT INTO higress.higress_plugin_key_auth (h_id, route_id, name, credential, deleted) VALUES
  -- one person, one key, one model: carried over as it is
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-zhaoyi', 'Qw36-27b70000000020260810zwg32',  0),
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-vqianer',    'Qw36-27b70000000020260810yset09', 0),
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-sunsan',     'Qw36-27b70000000020260810mnjbq7', 0),
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-lisi',   'Qw36-27b70000000020260810xgp8zq', 0),
  ('h1', '7c1e0f52-1b3a-4c55-9a10-0d2f6b7e8a91', 'minimax-m25-zhouwu',    'sk-m-20260520minimaxm25test255publ0073', 0),
  -- one key on two models: one member, both models
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'shared-liqiang',          'Qw36-27b70000000020260811shared1', 0),
  ('h1', 'b2d94c07-5e61-4f0a-8c3d-91a7e4f20c15', 'shared-liqiang',          'Qw36-27b70000000020260811shared1', 0),
  -- one person with a key per model: the keys do not reach the same models
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-vwuliu',     'Qw36-27b70000000020260810dqd1wf', 0),
  ('h1', '7c1e0f52-1b3a-4c55-9a10-0d2f6b7e8a91', 'minimax-m25-vwuliu',    'sk-m-20260521minimaxm25test255publ0101', 0),
  -- no user linked at all
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-legacy',       'Qw36-27b70000000020260101legacy1', 0),
  -- a user name without a phone number; a phone number that is no mobile number
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-nophone',      'Qw36-27b70000000020260812nophone', 0),
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-landline',     'Qw36-27b70000000020260812landln1', 0),
  -- one consumer linked to two people
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-teamkey',      'Qw36-27b70000000020260813teamkey', 0),
  -- one phone number under two names
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-chenwei',      'Qw36-27b70000000020260814chenwe1', 0),
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-chenwei2',     'Qw36-27b70000000020260814chenwe2', 0),
  -- values the new gateway refuses: too short, and a character outside letters, digits, _ and -
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-short',        'abc12345',                         0),
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-symbol',       'Qw36+27b/0000000020260815symbol=', 0),
  -- never read: a deleted key, and a key on a deleted route
  ('h1', '34ad3846-8d6d-404d-8dd4-f5005e5d5310', 'qwen36-27b-gone',         'Qw36-27b70000000020250101gone001', 1),
  ('h1', '00000000-0000-0000-0000-00000000dead', 'qwen25-old-zhaolei',      'Qw25-old70000000020240101zhaolei', 0);

INSERT INTO higress.higress_plugin_auth_consumer (h_id, name, app_name, user_name, is_admin, deleted) VALUES
  ('h1', 'qwen36-27b-zhaoyi', 'zhaoyi', 'opsadmin', 0, 0),
  ('h1', 'qwen36-27b-vqianer',    'vqianer',    'opsadmin', 0, 0),
  ('h1', 'qwen36-27b-sunsan',     'sunsan',     'opsadmin', 0, 0),
  ('h1', 'qwen36-27b-lisi',   'lisi',   'opsadmin', 0, 0),
  ('h1', 'minimax-m25-zhouwu',    'zhouwu',     'opsadmin', 0, 0),
  ('h1', 'shared-liqiang',          'liqiang',      'opsadmin', 0, 0),
  ('h1', 'qwen36-27b-vwuliu',     'vwuliu',     'opsadmin', 0, 0),
  ('h1', 'minimax-m25-vwuliu',    'vwuliu',     'opsadmin', 0, 0),
  -- an administrator's consumer: the query leaves its application and creator empty
  ('h1', 'qwen36-27b-legacy',       'legacy',       'admin',       1, 0),
  ('h1', 'qwen36-27b-nophone',      'nophone',      'opsadmin', 0, 0),
  ('h1', 'qwen36-27b-landline',     'landline',     'opsadmin', 0, 0),
  ('h1', 'qwen36-27b-teamkey',      'teamkey',      'opsadmin', 0, 0),
  ('h1', 'qwen36-27b-chenwei',      'chenwei',      'opsadmin', 0, 0),
  ('h1', 'qwen36-27b-chenwei2',     'chenwei2',     'opsadmin', 0, 0),
  ('h1', 'qwen36-27b-short',        'short',        'opsadmin', 0, 0),
  ('h1', 'qwen36-27b-symbol',       'symbol',       'opsadmin', 0, 0);

INSERT INTO maas.external_apikey_user_relation (apikey_name, user_name, phone_number, deleted) VALUES
  ('qwen36-27b-zhaoyi', '赵一',   '13900000009', 0),
  ('qwen36-27b-vqianer',    '钱二',     '18700000176', 0),
  ('qwen36-27b-sunsan',     '孙三',   '13800000909', 0),
  ('qwen36-27b-lisi',   '李四',   '18800000162', 0),
  ('minimax-m25-zhouwu',    'zhouwu', '13900000172', 0),
  ('shared-liqiang',          '李强',     '13600000321', 0),
  ('qwen36-27b-vwuliu',     '吴六',     '13700000233', 0),
  ('minimax-m25-vwuliu',    '吴六',     '13700000233', 0),
  ('qwen36-27b-nophone',      '周敏',     NULL,          0),
  ('qwen36-27b-landline',     '吴刚',     '027-87650000', 0),
  ('qwen36-27b-teamkey',      '郑洁',     '13500000411', 0),
  ('qwen36-27b-teamkey',      '冯涛',     '13500000412', 0),
  ('qwen36-27b-chenwei',      '陈伟',     '13400000555', 0),
  ('qwen36-27b-chenwei2',     '陈玮',     '13400000555', 0),
  ('qwen36-27b-short',        '孙琳',     '13300000666', 0),
  ('qwen36-27b-symbol',       '钱进',     '13300000777', 0),
  -- a removed relation is not read
  ('qwen36-27b-zhaoyi', '旧记录',   '13000000000', 1);
