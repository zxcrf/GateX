-- Portal menu entry for 用量透视 (/pivot), which main added after the Portal menu moved into the database: under
-- 用量与计费 between 调用明细 and 账单 & 充值, for the team and platform administrators, as in the standalone GateX
-- menu (gatex-web/src/navigation/menu.ts).
INSERT INTO portal_menu_items (parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)
SELECT id,'pivot','{"zh-CN":"用量透视","en":"Usage Pivot"}','ranking','按模型、团队、用户和 API Key 逐层下钻用量与费用','gatex','/pivot','["platform_admin","team_admin"]','{}','["/pivot"]','',5,TRUE
FROM portal_menu_items
WHERE key = 'billing'
ON CONFLICT (key) DO NOTHING;
