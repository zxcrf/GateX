-- 运营报表 (#168): the portal menu entry of /business-board is renamed from 业务用量看板, and its one-line
-- description says what the page now is (adoption, cost, model experience, the six-dimension pivot). The path and
-- the key stay /business-board so old links and bookmarks keep working (gatex-web/src/navigation/menu.ts,
-- docs/gatex/design/business-token-board.md). A database that already ran gatex_0046 gets the row updated here;
-- gatex_0046 itself carries the new words for a fresh install.
UPDATE portal_menu_items
SET labels = jsonb_set(labels, '{zh-CN}', '"运营报表"') || '{"en":"Operations Report"}'::jsonb,
    description = '面向运营的 Token 采用、成本归因、模型体验与六维运营透视报表',
    updated_at = now()
WHERE key = 'business-board';
