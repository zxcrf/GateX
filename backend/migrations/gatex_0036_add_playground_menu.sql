-- Add Model Playground (`/playground`) under the Models group and highlight
-- Model Plaza (`catalog`) when viewing model detail pages (`/catalog/:code`).

UPDATE portal_menu_items
SET
  active_for = '["/catalog"]'::jsonb,
  updated_at = NOW()
WHERE key = 'catalog'
  AND (active_for IS NULL OR active_for = '[]'::jsonb);

INSERT INTO portal_menu_items (parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)
SELECT id,'playground','{"zh-CN":"模型体验","en":"Model Playground"}','message2','直连网关在线体验对话、图像、向量与重排模型','gatex','/playground','["platform_admin", "team_admin", "team_member"]','{}','["/playground"]','',5,TRUE
FROM portal_menu_items
WHERE key = 'models'
ON CONFLICT (key) DO NOTHING;
