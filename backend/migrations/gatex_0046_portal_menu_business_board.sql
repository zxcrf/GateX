-- Portal menu entry for 业务用量看板 (/business-board, docs/gatex/design/business-token-board.md): under 概览
-- right after the dashboard, for the team and platform administrators, as in the standalone GateX menu
-- (gatex-web/src/navigation/menu.ts). The fixture internal/gatex/httpapi/portal_menu.json carries the
-- same entry; gatex_portal_menu_test.go seeds this file too.
INSERT INTO portal_menu_items (parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)
SELECT id,'business-board','{"zh-CN":"业务用量看板","en":"Business Board"}','chartBar','面向业务运营的 Token 采用度、部门/应用/用户排行与使用形态看板','gatex','/business-board','["platform_admin","team_admin"]','{}','["/business-board"]','',5,TRUE
FROM portal_menu_items
WHERE key = 'overview'
ON CONFLICT (key) DO NOTHING;
