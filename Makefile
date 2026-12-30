.PHONY: build build-backend build-frontend test test-backend test-frontend test-frontend-critical
.PHONY: build-console build-gatex-web test-gatex-web # GATEX-HOOK
.PHONY: test-affected test-backend-affected test-frontend-affected test-gatex-web-affected # GATEX-HOOK

# GATEX-HOOK: ref the *-affected targets diff against, and the changed-path list they share.
BASE_REF ?= origin/main
GATEX_CHANGED = { git diff --name-only "$(BASE_REF)...HEAD" 2>/dev/null; git diff --name-only; git diff --cached --name-only; git ls-files --others --exclude-standard; } | sort -u

FRONTEND_CRITICAL_VITEST := \
	src/i18n/__tests__/localeKeyCompleteness.spec.ts \
	src/api/__tests__/client.spec.ts \
	src/api/__tests__/tokenRefresh.spec.ts \
	src/api/__tests__/keys.bulkUpdate.spec.ts \
	src/composables/__tests__/useModelWhitelist.spec.ts \
	src/components/account/__tests__/OpenAIReferralCell.spec.ts \
	src/components/account/__tests__/OpenAIReferralCell.transport.spec.ts \
	src/components/account/__tests__/OpenAIQuotaResetCell.spark_shadow.spec.ts \
	src/constants/__tests__/platforms.spec.ts \
	src/components/account/__tests__/credentialsBuilder.platformCatalog.spec.ts \
	src/components/account/__tests__/CNProviderQuotaCell.spec.ts \
	src/components/account/__tests__/CreateAccountModal.spec.ts \
	src/components/account/__tests__/EditAccountModal.spec.ts \
	src/components/account/__tests__/credentialsBuilder.spec.ts \
	src/components/account/__tests__/OpenCodeGoProtocolRulesEditor.spec.ts \
	src/components/keys/__tests__/BulkEditKeysModal.spec.ts \
	src/components/admin/user/__tests__/UserPlatformQuotaModal.spec.ts \
	src/views/user/__tests__/KeysView.spec.ts \
	src/api/__tests__/channelMonitorV2.spec.ts \
	src/views/auth/__tests__/LinuxDoCallbackView.spec.ts \
	src/views/auth/__tests__/WechatCallbackView.spec.ts \
	src/views/user/__tests__/PaymentView.spec.ts \
	src/views/user/__tests__/PaymentResultView.spec.ts \
	src/views/user/__tests__/ChannelStatusView.mode.spec.ts \
	src/components/user/profile/__tests__/ProfileInfoCard.spec.ts \
	src/components/user/profile/__tests__/ProfileIdentityBindingsSection.spec.ts \
	src/views/admin/__tests__/SettingsView.spec.ts \
	src/features/channel-monitor-v2/__tests__/designSystem.structure.spec.ts \
	src/features/channel-monitor-v2/__tests__/monitorFormat.spec.ts \
	src/features/channel-monitor-v2/__tests__/monitorZoom.spec.ts \
	src/components/admin/channel/__tests__/PricingEntryCard.modelDefaultPrice.spec.ts

# 一键编译前后端
build: build-backend build-frontend

# 编译后端（复用 backend/Makefile）
build-backend:
	@$(MAKE) -C backend build

# 编译前端（需要已安装依赖）
# GATEX-HOOK: build-frontend = 上游控制台(base=/console/) + gatex-web，两者输出目录互相独立
build-frontend: build-console build-gatex-web

# GATEX-HOOK: 上游前端必须以 /console/ 为 base 构建，否则挂在 /console/ 下不可用
build-console:
	@pnpm --dir frontend run build --base=/console/
	@sh scripts/gatex/check-console-base.sh backend/internal/web/dist/index.html

# GATEX-HOOK: 新前端 -> backend/internal/web/gatexdist
build-gatex-web:
	@pnpm --dir gatex-web run build

# 运行测试（后端 + 前端）
test: test-backend test-frontend test-gatex-web # GATEX-HOOK: + test-gatex-web

test-backend:
	@$(MAKE) -C backend test

test-frontend:
	@pnpm --dir frontend run lint:check
	@pnpm --dir frontend run typecheck
	@$(MAKE) test-frontend-critical

test-frontend-critical:
	@pnpm --dir frontend exec vitest run $(FRONTEND_CRITICAL_VITEST)

# GATEX-HOOK: gatex-web lint + typecheck + vitest. Installs deps if missing; gatex-web-ci.yml installs first.
# Deliberately NOT part of test-frontend: upstream's backend-ci.yml `frontend` job only installs frontend/.
test-gatex-web:
	@test -d gatex-web/node_modules || pnpm --dir gatex-web install --frozen-lockfile
	@pnpm --dir gatex-web run lint:check
	@pnpm --dir gatex-web run typecheck
	@pnpm --dir gatex-web run test

# GATEX-HOOK: fast local verification of what BASE_REF...HEAD plus workspace changes can break.
test-affected: test-backend-affected test-frontend-affected test-gatex-web-affected

# GATEX-HOOK: backend/ only; the affected-package logic lives in backend/Makefile.
test-backend-affected:
	@$(MAKE) -C backend test-affected BASE_REF="$(BASE_REF)"

# GATEX-HOOK: frontend/ changes only; shared build inputs fall back to the full suite.
test-frontend-affected:
	@files="$$($(GATEX_CHANGED))"; \
	if ! printf '%s\n' "$$files" | grep -q '^frontend/'; then echo "test-frontend-affected: no frontend changes since $(BASE_REF), skipping"; exit 0; fi; \
	if printf '%s\n' "$$files" | grep -Eq '^frontend/(package\.json|pnpm-lock\.yaml|vite[^/]*\.config\.ts|tsconfig[^/]*)$$|^frontend/src/(router|i18n)/'; then \
		echo "test-frontend-affected: high-fanout frontend change, running full test-frontend"; \
		$(MAKE) test-frontend; \
	else \
		pnpm --dir frontend run typecheck; \
		pnpm --dir frontend exec vitest run --changed "$(BASE_REF)" --passWithNoTests; \
	fi

# GATEX-HOOK: gatex-web/ changes only; shared build inputs fall back to the full suite.
test-gatex-web-affected:
	@files="$$($(GATEX_CHANGED))"; \
	if ! printf '%s\n' "$$files" | grep -q '^gatex-web/'; then echo "test-gatex-web-affected: no gatex-web changes since $(BASE_REF), skipping"; exit 0; fi; \
	if printf '%s\n' "$$files" | grep -Eq '^gatex-web/(package\.json|pnpm-lock\.yaml|vite[^/]*\.config\.ts|tsconfig[^/]*)$$|^gatex-web/src/router/'; then \
		echo "test-gatex-web-affected: high-fanout gatex-web change, running full test-gatex-web"; \
		$(MAKE) test-gatex-web; \
	else \
		test -d gatex-web/node_modules || pnpm --dir gatex-web install --frozen-lockfile; \
		pnpm --dir gatex-web run typecheck; \
		pnpm --dir gatex-web exec vitest run --changed "$(BASE_REF)" --passWithNoTests; \
	fi
