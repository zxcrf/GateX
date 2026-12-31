-- Portal menu entry for 运维智能体 (/platform/ops-agent, #211): under 系统, right after 后台任务与调度,
-- for the platform administrator only. The fixture internal/gatex/httpapi/portal_menu.json carries the
-- same entry and gatex_portal_menu_test.go seeds this file too.
INSERT INTO portal_menu_items (parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)
SELECT id,'p-ops-agent','{"zh-CN":"运维智能体","en":"Ops Agent"}','message2','平台管理员专属运维智能体：按可用模型对话排障，工具调用与审批全程持久化审计','gatex','/platform/ops-agent','["platform_admin"]','{}','[]','',48,TRUE
FROM portal_menu_items
WHERE key = 'system'
ON CONFLICT (key) DO NOTHING;
