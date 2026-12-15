-- Portal menu entries for pages main added after the Portal menu moved into the database:
-- 套餐订购 (/platform/subscriptions) and FinOps (/platform/finops), both under 用量与计费 after 账单 & 充值,
-- the platform administrator's, as in the standalone GateX menu (gatex-web/src/navigation/menu.ts).
INSERT INTO portal_menu_items (parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)
SELECT id,'p-subscriptions','{"zh-CN":"套餐订购","en":"Plan Subscriptions"}','tags','成员的套餐订购关系，以及套餐的档位与额度维护','gatex','/platform/subscriptions','["platform_admin"]','{}','["/platform/subscriptions"]','',20,TRUE
FROM portal_menu_items
WHERE key = 'billing'
ON CONFLICT (key) DO NOTHING;

INSERT INTO portal_menu_items (parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)
SELECT id,'p-finops','{"zh-CN":"FinOps","en":"FinOps"}','wallet','上月 GPU 算力账单、资源利用率与财务优化建议','gatex','/platform/finops','["platform_admin"]','{}','["/platform/finops"]','',30,TRUE
FROM portal_menu_items
WHERE key = 'billing'
ON CONFLICT (key) DO NOTHING;

-- Higress 迁移 follows the server switch gatex.higress_import.enabled (off by default), as in the standalone menu:
-- the menu handler reports it as the GateX capability gatex.higress_import.
UPDATE portal_menu_items
SET capability = 'gatex.higress_import', updated_at = NOW()
WHERE key = 'p-higress-import' AND capability = '';
