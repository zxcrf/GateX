-- Portal AIStack entries for the AIStack feat/portal-micro-entry line, as tuned by hand on the first Portal
-- deployment.
--
-- Removed: pages that line does not ship, which open as 404 in the micro frontend (推理池, 参数调优, 模型调试,
-- 能力测评, 主机体检, 算子追踪). None has children; nothing else references a menu row.
DELETE FROM portal_menu_items
WHERE key IN (
  'aistack-inference-pools',
  'aistack-inference-tuning',
  'aistack-gpustack-chat',
  'aistack-model-evaluations',
  'aistack-host-checks',
  'aistack-operator-tracing'
);

-- Added: 运维看板 under 资源, right after GPU 利用率.
INSERT INTO portal_menu_items (parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)
SELECT id,'aistack-ops-dashboard','{"zh-CN":"运维看板","en":"Ops Dashboard"}','dashboard','硬件健康、软件组件与集群拓扑','aistack','/admin/ops-dashboard','["platform_admin"]','{}','["/admin/ops-dashboard"]','',1,TRUE
FROM portal_menu_items
WHERE key = 'aistack-resources'
ON CONFLICT (key) DO NOTHING;

-- Renamed: the Benchmark group reads 推理基准 in Chinese; its pages go library first, then tasks and reports.
UPDATE portal_menu_items
SET labels = jsonb_set(labels, '{zh-CN}', '"推理基准"'), updated_at = NOW()
WHERE key = 'aistack-benchmark';

UPDATE portal_menu_items
SET sort_order = 0, updated_at = NOW()
WHERE key = 'aistack-model-endpoints';

UPDATE portal_menu_items
SET sort_order = 10, updated_at = NOW()
WHERE key = 'aistack-datasets';

UPDATE portal_menu_items
SET labels = jsonb_set(labels, '{zh-CN}', '"分词器"'), icon = 'routingTable', sort_order = 20, updated_at = NOW()
WHERE key = 'aistack-tokenizers';

UPDATE portal_menu_items
SET sort_order = 30, updated_at = NOW()
WHERE key = 'aistack-benchmark-tasks';

UPDATE portal_menu_items
SET icon = 'inbox', sort_order = 40, updated_at = NOW()
WHERE key = 'aistack-test-templates';

UPDATE portal_menu_items
SET sort_order = 50, updated_at = NOW()
WHERE key = 'aistack-benchmark-reports';
