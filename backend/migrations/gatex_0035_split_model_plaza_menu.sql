-- Split model catalog navigation into two clear entries:
--   1. `catalog` ("模型广场" / "Model Plaza"): visible to all roles (including platform_admin)
--      so every user can browse callable published models, prices, and code examples.
--   2. `p-models` ("模型管理" / "Model Management"): visible to platform_admin for managing
--      catalog drafts, provider sources, pricing, and publication.

UPDATE portal_menu_items
SET
  labels = '{"zh-CN":"模型广场", "en":"Model Plaza"}'::jsonb,
  roles = '["platform_admin", "team_admin", "team_member"]'::jsonb,
  description = '浏览可调用的已发布模型、价格与调用示例',
  updated_at = NOW()
WHERE key = 'catalog'
  AND labels->>'zh-CN' = '模型目录';

UPDATE portal_menu_items
SET
  labels = '{"zh-CN":"模型管理", "en":"Model Management"}'::jsonb,
  updated_at = NOW()
WHERE key = 'p-models'
  AND labels->>'zh-CN' = '模型目录';
