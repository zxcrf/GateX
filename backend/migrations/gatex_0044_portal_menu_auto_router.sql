-- Portal menu entry for 智能路由 (/platform/auto-router), under 模型服务
-- between 调度策略 (40) and 限流策略 (50), for platform administrators.
INSERT INTO portal_menu_items (parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)
SELECT id,'p-auto-router','{"zh-CN":"智能路由","en":"Auto Router"}','routingTable','配置对外虚拟入口、三档模型池与灰度策略，按请求复杂度自动分流模型','gatex','/platform/auto-router','["platform_admin"]','{}','["/platform/auto-router"]','',45,TRUE
FROM portal_menu_items
WHERE key = 'models'
ON CONFLICT (key) DO NOTHING;
