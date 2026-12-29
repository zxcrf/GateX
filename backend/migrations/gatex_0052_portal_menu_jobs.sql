-- Portal menu entry for 后台任务与调度 (/platform/jobs, docs/gatex/design/job-queue.md §8.1): under 系统, right
-- after 系统状态, for the platform administrator, as in the standalone GateX menu (gatex-web/src/navigation/
-- menu.ts). The fixture internal/gatex/httpapi/portal_menu.json carries the same entry and
-- gatex_portal_menu_test.go seeds this file too.
INSERT INTO portal_menu_items (parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)
SELECT id,'p-jobs','{"zh-CN":"后台任务与调度","en":"Jobs & Schedules"}','calendarClock','平台异步作业队列与定时调度：补齐缺口、手动回填、熔断暂停与死信重放','gatex','/platform/jobs','["platform_admin"]','{}','[]','',45,TRUE
FROM portal_menu_items
WHERE key = 'system'
ON CONFLICT (key) DO NOTHING;
