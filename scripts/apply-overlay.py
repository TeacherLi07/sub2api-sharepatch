#!/usr/bin/env python3
"""Apply the sharepatch overlay to one exact Sub2API release checkout."""

from __future__ import annotations

import argparse
import re
import shutil
import subprocess
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]


def fail(message: str) -> None:
    raise SystemExit(f"apply-overlay: {message}")


def run(*args: str, cwd: Path | None = None) -> str:
    try:
        result = subprocess.run(args, cwd=cwd, check=True, text=True, capture_output=True)
    except subprocess.CalledProcessError as exc:
        fail(f"command failed ({' '.join(args)}): {exc.stderr.strip()}")
    return result.stdout.strip()


def patch_text(path: Path, old: str, new: str, label: str) -> None:
    text = path.read_text()
    if old not in text:
        if new in text:
            return
        fail(f"{label}: anchor is missing in {path}")
    count = text.count(old)
    if count != 1:
        fail(f"{label}: expected one anchor in {path}, found {count}")
    path.write_text(text.replace(old, new, 1))


def patch_all(path: Path, old: str, new: str, label: str) -> None:
    text = path.read_text()
    if old not in text:
        if new in text:
            return
        fail(f"{label}: anchor is missing in {path}")
    path.write_text(text.replace(old, new))


def remove_text(path: Path, old: str, label: str) -> None:
    text = path.read_text()
    if old not in text:
        return
    count = text.count(old)
    if count != 1:
        fail(f"{label}: expected one anchor in {path}, found {count}")
    path.write_text(text.replace(old, "", 1))


def patch_regex(path: Path, pattern: str, replacement: str, label: str, marker: str) -> None:
    text = path.read_text()
    if marker in text:
        return
    updated, count = re.subn(pattern, replacement, text, flags=re.MULTILINE)
    if count != 1:
        fail(f"{label}: expected one regex anchor in {path}, found {count}")
    path.write_text(updated)


def copy_tree(source: Path, destination: Path) -> None:
    if not source.is_dir():
        fail(f"overlay source directory is missing: {source}")
    shutil.copytree(source, destination, dirs_exist_ok=True)


def infer_github_repo() -> str:
    remote = run("git", "remote", "get-url", "origin", cwd=ROOT)
    match = re.search(r"github\.com[:/]([^/]+/[^/.]+?)(?:\.git)?$", remote, re.IGNORECASE)
    if not match:
        fail(f"origin must be a GitHub owner/repository URL, got {remote!r}")
    return match.group(1)


def register_sharepatch_routes(router: Path) -> None:
    patch_regex(
        router,
        r"^([ \t]+)(routes\.RegisterPaymentRoutes\()",
        r"\1routes.RegisterSharepatchRoutes(v1, h.Sharepatch, h.Admin.Account, jwtAuth, adminAuth, auditLog)\n\1\2",
        "shared billing API route registration",
        "routes.RegisterSharepatchRoutes(v1, h.Sharepatch, h.Admin.Account, jwtAuth, adminAuth, auditLog)",
    )


def apply_backend(upstream: Path, patch_repo: str) -> None:
    backend = upstream / "backend"
    copy_tree(ROOT / "overlay/backend/internal/sharepatch", backend / "internal/sharepatch")
    copy_tree(ROOT / "overlay/backend/internal/handler/admin", backend / "internal/handler/admin")
    shutil.copy2(ROOT / "overlay/backend/internal/server/routes/sharepatch_accounts_test.go", backend / "internal/server/routes/sharepatch_accounts_test.go")
    routes_source = ROOT / "overlay/backend/internal/server/routes/sharepatch.go"
    if not routes_source.is_file():
        fail(f"overlay route file is missing: {routes_source}")
    shutil.copy2(routes_source, backend / "internal/server/routes/sharepatch.go")
    shutil.copy2(ROOT / "overlay/backend/internal/service/sharepatch_account_snapshot.go", backend / "internal/service/sharepatch_account_snapshot.go")
    shutil.copy2(ROOT / "overlay/backend/internal/service/sharepatch_account_snapshot_test.go", backend / "internal/service/sharepatch_account_snapshot_test.go")
    shutil.copy2(ROOT / "overlay/backend/internal/service/sharepatch_account_pool_errors.go", backend / "internal/service/sharepatch_account_pool_errors.go")
    # Keep upstream query/persistence logic, suppress only automatic reset side effects
    # for quota reads originating from the member overview. Checked anchors fail on drift.
    usage_service = backend / "internal/service/account_usage_service.go"
    for condition in (
        "account.ParentAccountID != nil && adminaccess.RestrictedFromContext(ctx) == nil",
        "err == nil && adminaccess.RestrictedFromContext(ctx) == nil",
    ):
        patch_text(
            usage_service, condition + " {", condition + " && !sharepatchQuotaReadOnly(ctx) {",
            "member quota read must not notify automatic quota reset",
        )
    update_test = ROOT / "overlay/backend/internal/service/update_service_sharepatch_test.go"
    shutil.copy2(update_test, backend / "internal/service/update_service_sharepatch_test.go")

    handler_file = backend / "internal/handler/handler.go"
    patch_text(
        handler_file,
        '\t"github.com/Wei-Shaw/sub2api/internal/securityaudit"\n',
        '\t"github.com/Wei-Shaw/sub2api/internal/securityaudit"\n'
        '\t"github.com/Wei-Shaw/sub2api/internal/sharepatch"\n',
        "handler package import",
    )
    patch_regex(
        handler_file,
        r"(?m)^(\s*BatchImage\s+\*BatchImageHandler\s*)$",
        r"\1\n\tSharepatch *sharepatch.Handler",
        "sharepatch handler field",
        "Sharepatch *sharepatch.Handler",
    )

    handler_wire = backend / "internal/handler/wire.go"
    patch_text(
        handler_wire,
        "import (\n",
        'import (\n\t"database/sql"\n',
        "handler wire standard imports",
    )
    patch_text(
        handler_wire,
        '\t"github.com/Wei-Shaw/sub2api/internal/service"\n',
        '\t"github.com/Wei-Shaw/sub2api/internal/service"\n'
        '\t"github.com/Wei-Shaw/sub2api/internal/sharepatch"\n',
        "handler wire sharepatch import",
    )
    insert = (
        "func ProvideSharepatchHandler(db *sql.DB, cfg *config.Config, accounts *service.AccountService, tokens *service.OpenAITokenProvider) (*sharepatch.Handler, error) {\n"
        "\th, err := sharepatch.NewHandler(db, cfg.RunMode)\n\tif err == nil {\n\t\th.StartExternal(admin.ExternalAuth(accounts, tokens))\n\t}\n\treturn h, err\n"
        "}\n\n"
    )
    patch_regex(
        handler_wire,
        r"^(?://[^\n]*\n)*var[ \t]+ProviderSet[ \t]*=[ \t]*wire\.NewSet\(",
        insert + r"\g<0>",
        "sharepatch handler provider",
        "func ProvideSharepatchHandler(",
    )

    patch_regex(
        handler_wire,
        r"(?m)^(\s*_\s+\*service\.OpenAIQuotaAutoResetService,)\n(\) \*Handlers \{)$",
        r"\tsharepatchHandler *sharepatch.Handler,\n\1\n\2",
        "ProvideHandlers dependency",
        "sharepatchHandler *sharepatch.Handler",
    )
    patch_regex(
        handler_wire,
        r"(?m)^(\s*BatchImage:\s+batchImageHandler,)\s*$",
        r"\1\n\t\tSharepatch: sharepatchHandler,",
        "ProvideHandlers sharepatch field",
        "Sharepatch: sharepatchHandler,",
    )
    patch_text(
        handler_wire,
        "\tProvideBatchImageHandler,\n",
        "\tProvideBatchImageHandler,\n\tProvideSharepatchHandler,\n",
        "sharepatch Wire provider registration",
    )

    router_file = backend / "internal/server/router.go"
    register_sharepatch_routes(router_file)
    admin_user_handler = backend / "internal/handler/admin/user_handler.go"
    patch_text(
        admin_user_handler,
        '\t"log/slog"\n',
        '\t"log/slog"\n\t"net/http"\n',
        "admin user delete status code import",
    )
    patch_text(
        admin_user_handler,
        "\terr = h.adminService.DeleteUser(c.Request.Context(), userID)\n\tif err != nil {\n\t\tresponse.ErrorFrom(c, err)\n\t\treturn\n\t}\n",
        "\terr = h.adminService.DeleteUser(c.Request.Context(), userID)\n\tif err != nil {\n"
        "\t\tif strings.Contains(err.Error(), \"user has current-cycle usage\") {\n"
        "\t\t\tresponse.Error(c, http.StatusConflict, \"This user has current-cycle usage; disable the account instead of deleting it.\")\n"
        "\t\t\treturn\n"
        "\t\t}\n\t\tresponse.ErrorFrom(c, err)\n\t\treturn\n\t}\n",
        "surface the consumed-user deletion guard",
    )
    http_file = backend / "internal/server/http.go"
    patch_text(
        http_file,
        "\tr.Use(middleware2.Recovery())\n",
        "\tr.Use(middleware2.Recovery())\n\tr.Use(handlers.Sharepatch.Gate())\n",
        "shared billing request gate",
    )

    # v0.2.20 dispatches MCP tools through a separate Gin engine. The outer
    # request's /mcp path cannot enforce the target REST operation's guards.
    mcp_routes = backend / "internal/server/routes/mcp.go"
    if mcp_routes.exists():
        patch_text(
            mcp_routes,
            "\tinner.Use(gin.Recovery())\n",
            "\tinner.Use(gin.Recovery())\n\tinner.Use(h.Sharepatch.Gate())\n",
            "enforce shared billing restrictions on MCP management dispatch",
        )
        shutil.copy2(
            ROOT / "overlay/backend/internal/server/routes/mcp_sharepatch_test.go",
            mcp_routes.with_name("mcp_sharepatch_test.go"),
        )

    billing_file = backend / "internal/repository/usage_billing_repo.go"
    patch_text(
        billing_file,
        '\t"github.com/Wei-Shaw/sub2api/internal/service"\n',
        '\t"github.com/Wei-Shaw/sub2api/internal/service"\n'
        '\t"github.com/Wei-Shaw/sub2api/internal/sharepatch"\n',
        "single balance billing sharepatch import",
    )
    patch_text(
        billing_file,
        "\tif !applied {\n\t\treturn &service.UsageBillingApplyResult{Applied: false}, nil\n\t}\n\n\tresult := &service.UsageBillingApplyResult{Applied: true}\n",
        "\tif !applied {\n\t\treturn &service.UsageBillingApplyResult{Applied: false}, nil\n\t}\n"
        "\tif cmd.BalanceCost > 0 {\n"
        "\t\tif _, err := tx.ExecContext(ctx, `SELECT set_config('sharepatch.billing', 'on', TRUE)`); err != nil {\n"
        "\t\t\treturn nil, err\n"
        "\t\t}\n"
        "\t}\n\n\tresult := &service.UsageBillingApplyResult{Applied: true}\n",
        "billing transaction marker",
    )
    patch_text(
        billing_file,
        "\tif err := r.applyUsageBillingEffects(ctx, tx, cmd, result); err != nil {\n"
        "\t\treturn nil, err\n"
        "\t}\n",
        "\tif err := r.applyUsageBillingEffects(ctx, tx, cmd, result); err != nil {\n"
        "\t\treturn nil, err\n"
        "\t}\n"
        "\tif sharepatch.UnifiedBillingRequired() && cmd.BalanceCost > 0 {\n"
        "\t\tamount := usageBillingAmount(cmd.BalanceCost).StringFixed(8)\n"
        "\t\tif err := sharepatch.RecordBalanceUsageBatch(ctx, tx, amount, []sharepatch.BalanceUsage{{\n"
        "\t\t\tUserID: cmd.UserID, AccountID: cmd.AccountID, APIKeyID: cmd.APIKeyID,\n"
        "\t\t\tRequestID: cmd.RequestID, RequestFingerprint: cmd.RequestFingerprint, USDAmount: amount,\n"
        "\t\t}}); err != nil {\n"
        "\t\t\treturn nil, err\n"
        "\t\t}\n"
        "\t}\n",
        "record final single-request balance usage",
    )

    batch_billing_file = billing_file.with_name("usage_billing_batch_repo.go")
    billing_contract = backend / "internal/service/usage_billing.go"
    if not batch_billing_file.is_file() and "type UsageBillingBatchRepository interface" in billing_contract.read_text():
        fail(f"batch billing is available but its repository source is missing: {batch_billing_file}")
    if batch_billing_file.exists():
        patch_text(
            batch_billing_file,
            '\t"github.com/Wei-Shaw/sub2api/internal/service"\n',
            '\t"github.com/Wei-Shaw/sub2api/internal/service"\n'
            '\t"github.com/Wei-Shaw/sub2api/internal/sharepatch"\n',
            "batch balance billing sharepatch import",
        )
        # ApplyBatch claims request keys before entering the balance helper.
        # Only a batch with newly claimed balance charges reaches the update.
        patch_text(
            batch_billing_file,
            "\tgroup := groups[userID]\n\tif group == nil {\n\t\treturn nil\n\t}\n\n\tvar newBalance decimal.Decimal\n",
            "\tgroup := groups[userID]\n\tif group == nil {\n\t\treturn nil\n\t}\n"
            "\tif _, err := tx.ExecContext(ctx, `SELECT set_config('sharepatch.billing', 'on', TRUE)`); err != nil {\n"
            "\t\treturn err\n\t}\n\n\tvar newBalance decimal.Decimal\n",
            "batch billing transaction marker",
        )
        patch_text(
            batch_billing_file,
            "\tif err != nil {\n"
            "\t\treturn err\n"
            "\t}\n\n"
            "\trunning := newBalance.Add(group.sum)\n",
            "\tif err != nil {\n"
            "\t\treturn err\n"
            "\t}\n\n"
            "\tif sharepatch.UnifiedBillingRequired() {\n"
            "\t\tcharges := make([]sharepatch.BalanceUsage, 0, len(group.indexes))\n"
            "\t\tfor _, i := range group.indexes {\n"
            "\t\t\tcmd := cmds[i]\n"
            "\t\t\tcharges = append(charges, sharepatch.BalanceUsage{\n"
            "\t\t\t\tUserID: cmd.UserID, AccountID: cmd.AccountID, APIKeyID: cmd.APIKeyID,\n"
            "\t\t\t\tRequestID: cmd.RequestID, RequestFingerprint: cmd.RequestFingerprint,\n"
            "\t\t\t\tUSDAmount: usageBillingAmount(cmd.BalanceCost).StringFixed(8),\n"
            "\t\t\t})\n"
            "\t\t}\n"
            "\t\tif err := sharepatch.RecordBalanceUsageBatch(ctx, tx, group.sum.StringFixed(8), charges); err != nil {\n"
            "\t\t\treturn err\n"
            "\t\t}\n"
            "\t}\n\n"
            "\trunning := newBalance.Add(group.sum)\n",
            "record final batch balance usage",
        )
        batch_test = backend / "internal/sharepatch/batch_billing_test.go"
        shutil.copy2(ROOT / "overlay/backend/tests/batch_billing_test.go", batch_test)

    # The account pool belongs to sharepatch, while the choice is accepted by
    # the normal account-create API. A reserved JSON key is consumed by the
    # account INSERT trigger in the same statement, making assignment atomic.
    admin_service_contract = backend / "internal/service/admin_service.go"
    patch_text(
        admin_service_contract,
        "type CreateAccountInput struct {\n"
        "\tProxyMode          string // 受限写入在验权后选择代理。\n",
        "type CreateAccountInput struct {\n"
        "\tProxyMode          string // 受限写入在验权后选择代理。\n"
        "\tBillingPoolID      *int64 // Sharepatch 分摊池；nil/0 表示不参与分摊。\n",
        "account create billing pool input",
    )
    admin_account_service = backend / "internal/service/admin_account.go"
    patch_text(
        admin_account_service,
        '\t"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"\n',
        '\t"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"\n'
        '\t"github.com/Wei-Shaw/sub2api/internal/sharepatch"\n',
        "account create billing pool sharepatch import",
    )
    patch_text(
        admin_account_service,
        "\tdelete(accountExtra, OpenCodeGoUsageSnapshotExtraKey)\n",
        "\tdelete(accountExtra, OpenCodeGoUsageSnapshotExtraKey)\n"
        "\tdelete(accountExtra, sharepatch.AccountPoolExtraKey)\n"
        "\tif input.BillingPoolID != nil {\n"
        "\t\tif *input.BillingPoolID < 0 {\n"
        "\t\t\treturn nil, infraerrors.BadRequest(\"INVALID_BILLING_POOL\", \"billing_pool_id must be nonnegative\")\n"
        "\t\t}\n"
        "\t\tif *input.BillingPoolID > 0 {\n"
        "\t\t\tif accountExtra == nil {\n"
        "\t\t\t\taccountExtra = make(map[string]any)\n"
        "\t\t\t}\n"
        "\t\t\taccountExtra[sharepatch.AccountPoolExtraKey] = *input.BillingPoolID\n"
        "\t\t}\n"
        "\t}\n",
        "account create billing pool extra bridge",
    )
    patch_text(
        admin_account_service,
        "\tif err := s.accountRepo.Create(ctx, account); err != nil {\n\t\treturn nil, err\n\t}\n",
        "\tif err := s.accountRepo.Create(ctx, account); err != nil {\n"
        "\t\treturn nil, sharepatchAccountPoolCreateError(err)\n\t}\n",
        "account create billing pool foreign key mapping",
    )

    account_handler = backend / "internal/handler/admin/account_handler.go"
    patch_text(
        account_handler,
        "\tConfirmMixedChannelRisk *bool          `json:\"confirm_mixed_channel_risk\"` // 用户确认混合渠道风险\n"
        "}\n\n// UpdateAccountRequest",
        "\tConfirmMixedChannelRisk *bool          `json:\"confirm_mixed_channel_risk\"` // 用户确认混合渠道风险\n"
        "\tBillingPoolID           *int64         `json:\"billing_pool_id\"`\n"
        "}\n\n// UpdateAccountRequest",
        "account create billing pool request field",
    )
    patch_text(
        account_handler,
        "\t\taccount, execErr := h.adminService.CreateAccount(ctx, &service.CreateAccountInput{\n"
        "\t\t\tName:                  req.Name,\n",
        "\t\taccount, execErr := h.adminService.CreateAccount(ctx, &service.CreateAccountInput{\n"
        "\t\t\tBillingPoolID:         req.BillingPoolID,\n"
        "\t\t\tName:                  req.Name,\n",
        "account create billing pool request mapping",
    )
    patch_text(
        account_handler,
        "\t\t\taccount, err := h.adminService.CreateAccount(ctx, &service.CreateAccountInput{\n"
        "\t\t\t\tName:                  item.Name,\n",
        "\t\t\taccount, err := h.adminService.CreateAccount(ctx, &service.CreateAccountInput{\n"
        "\t\t\t\tBillingPoolID:         item.BillingPoolID,\n"
        "\t\t\t\tName:                  item.Name,\n",
        "batch account create billing pool request mapping",
    )
    account_pool_test = backend / "internal/service/sharepatch_account_pool_test.go"
    shutil.copy2(ROOT / "overlay/backend/internal/service/sharepatch_account_pool_test.go", account_pool_test)
    openai_oauth_handler = backend / "internal/handler/admin/openai_oauth_handler.go"
    patch_text(
        openai_oauth_handler,
        "type OpenAICodexPATCreateRequest struct {\n"
        "\tAccessToken             string         `json:\"access_token\" binding:\"required\"`\n",
        "type OpenAICodexPATCreateRequest struct {\n"
        "\tAccessToken             string         `json:\"access_token\" binding:\"required\"`\n"
        "\tBillingPoolID           *int64         `json:\"billing_pool_id\"`\n",
        "codex PAT create billing pool request field",
    )
    patch_text(
        openai_oauth_handler,
        "\taccount, err := h.adminService.CreateAccount(c.Request.Context(), &service.CreateAccountInput{\n"
        "\t\tName:                  buildOpenAICodexPATAccountName(req.Name, tokenInfo),\n",
        "\taccount, err := h.adminService.CreateAccount(c.Request.Context(), &service.CreateAccountInput{\n"
        "\t\tBillingPoolID:         req.BillingPoolID,\n"
        "\t\tName:                  buildOpenAICodexPATAccountName(req.Name, tokenInfo),\n",
        "codex PAT create billing pool request mapping",
    )

    legacy_file = backend / "internal/service/gateway_usage_billing.go"
    patch_text(
        legacy_file,
        '\t"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"\n',
        '\t"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"\n'
        '\t"github.com/Wei-Shaw/sub2api/internal/sharepatch"\n',
        "legacy billing patch mode import",
    )
    patch_text(
        legacy_file,
        "\t\t// The legacy path is only a fallback for standard billing. Simple mode\n"
        "\t\t// must retain request-id deduplication and never bill other balances.\n"
        "\t\tpostUsageBilling(ctx, p, deps)\n"
        "\t\treturn true, nil\n",
        "\t\t// Sharepatch activates fail-closed billing here; upstream unit/degraded tests retain the fallback.\n"
        "\t\tif sharepatch.UnifiedBillingRequired() {\n"
        "\t\t\treturn false, errors.New(\"unified usage billing repository unavailable; refusing legacy balance deduction\")\n"
        "\t\t}\n"
        "\t\tpostUsageBilling(ctx, p, deps)\n"
        "\t\treturn true, nil\n",
        "disable legacy billing fallback only in sharepatch mode",
    )

    auth_service = backend / "internal/service/auth_service.go"
    patch_text(
        auth_service,
        "func (s *AuthService) resolveSignupGrantPlan(ctx context.Context, signupSource string) signupGrantPlan {\n\tplan := signupGrantPlan{}\n",
        "func (s *AuthService) resolveSignupGrantPlan(ctx context.Context, signupSource string) (plan signupGrantPlan) {\n"
        "\tsharedBilling := s.sharedBillingActive(ctx)\n"
        "\tdefer func() {\n"
        "\t\tif sharedBilling {\n"
        "\t\t\tplan.Balance = 10000000\n"
        "\t\t\tplan.Subscriptions = nil\n"
        "\t\t}\n"
        "\t}()\n"
        "\tplan = signupGrantPlan{}\n",
        "shared billing signup grants",
    )
    if "func (s *AuthService) sharedBillingActive(ctx context.Context) bool" not in auth_service.read_text():
        helper = (
            "func (s *AuthService) sharedBillingActive(ctx context.Context) bool {\n"
            "\tif s == nil || s.entClient == nil {\n\t\treturn false\n\t}\n"
            "\trows, err := s.entClient.QueryContext(ctx, `SELECT active FROM sharepatch_state WHERE id = 1`)\n"
            "\tif err != nil {\n\t\treturn false\n\t}\n"
            "\tdefer rows.Close()\n"
            "\tif !rows.Next() {\n\t\treturn false\n\t}\n"
            "\tvar active bool\n"
            "\treturn rows.Scan(&active) == nil && active\n"
            "}\n\n"
        )
        marker = "func (s *AuthService) resolveSignupGrantPlan(ctx context.Context, signupSource string) (plan signupGrantPlan) {\n"
        patch_text(auth_service, marker, helper + marker, "shared billing state helper")
    patch_text(
        auth_service,
        "if promoCode != \"\" && s.promoService != nil && s.settingService != nil && s.settingService.IsPromoCodeEnabled(ctx) {",
        "if promoCode != \"\" && !s.sharedBillingActive(ctx) && s.promoService != nil && s.settingService != nil && s.settingService.IsPromoCodeEnabled(ctx) {",
        "disable signup promo credits",
    )
    patch_text(
        auth_service,
        "if user == nil || user.ID <= 0 || promoCode == \"\" || s.promoService == nil || s.settingService == nil || !s.settingService.IsPromoCodeEnabled(ctx) {",
        "if user == nil || user.ID <= 0 || promoCode == \"\" || s.sharedBillingActive(ctx) || s.promoService == nil || s.settingService == nil || !s.settingService.IsPromoCodeEnabled(ctx) {",
        "disable OAuth signup promo credits",
    )
    first_bind = backend / "internal/service/auth_oauth_first_bind.go"
    patch_text(
        first_bind,
        "\tif !enabled {\n\t\treturn nil\n\t}\n\n\tclient := s.entClient\n",
        "\tif !enabled {\n\t\treturn nil\n\t}\n"
        "\tif s.sharedBillingActive(ctx) {\n"
        "\t\tproviderDefaults.Balance = 0\n"
        "\t\tproviderDefaults.Subscriptions = nil\n"
        "\t}\n\n\tclient := s.entClient\n",
        "disable first-bind credits and subscriptions",
    )

    update_service = backend / "internal/service/update_service.go"
    patch_text(
        update_service,
        'githubRepo     = "Wei-Shaw/sub2api"',
        f'githubRepo     = "{patch_repo}"',
        "bind updater to patch repository",
    )
    old_compare = (
        "func compareVersions(current, latest string) int {\n"
        "\tcurrentParts := parseVersion(current)\n"
        "\tlatestParts := parseVersion(latest)\n\n"
        "\tfor i := 0; i < 3; i++ {\n"
        "\t\tif currentParts[i] < latestParts[i] {\n"
        "\t\t\treturn -1\n"
        "\t\t}\n"
        "\t\tif currentParts[i] > latestParts[i] {\n"
        "\t\t\treturn 1\n"
        "\t\t}\n"
        "\t}\n"
        "\treturn 0\n"
        "}\n"
    )
    new_compare = (
        "func compareVersions(current, latest string) int {\n"
        "\tcurrentParts := parseVersion(current)\n"
        "\tlatestParts := parseVersion(latest)\n"
        "\tfor i := 0; i < 3; i++ {\n"
        "\t\tif currentParts[i] < latestParts[i] { return -1 }\n"
        "\t\tif currentParts[i] > latestParts[i] { return 1 }\n"
        "\t}\n"
        "\tcurrentRevision, currentIsShare := parseSharepatchRevision(current)\n"
        "\tlatestRevision, latestIsShare := parseSharepatchRevision(latest)\n"
        "\tif currentIsShare != latestIsShare {\n"
        "\t\tif currentIsShare { return 1 }; return -1\n"
        "\t}\n"
        "\tif currentRevision < latestRevision { return -1 }\n"
        "\tif currentRevision > latestRevision { return 1 }\n"
        "\treturn 0\n"
        "}\n\n"
        "func parseSharepatchRevision(version string) (int, bool) {\n"
        "\tversion = strings.TrimPrefix(version, \"v\")\n"
        "\tmarker := \"-share.\"\n"
        "\tindex := strings.LastIndex(version, marker)\n"
        "\tif index < 0 { return 0, false }\n"
        "\trevision, err := strconv.Atoi(version[index+len(marker):])\n"
        "\tif err != nil || revision < 0 { return 0, false }\n"
        "\treturn revision, true\n"
        "}\n"
    )
    patch_text(update_service, old_compare, new_compare, "sharepatch-aware version comparison")

    dockerfile = upstream / "Dockerfile"
    patch_text(
        dockerfile,
        'LABEL org.opencontainers.image.source="https://github.com/Wei-Shaw/sub2api"',
        f'LABEL org.opencontainers.image.source="https://github.com/{patch_repo}"',
        "container source label",
    )
    patch_text(
        dockerfile,
        "CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build \\\n",
        "CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -p=2 \\\n",
        "bound Docker Go build parallelism",
    )
    patch_text(
        dockerfile,
        "# Create data directory\n"
        "RUN mkdir -p /app/data && chown sub2api:sub2api /app/data\n",
        "# The updater creates temporary files and atomically replaces the binary in /app.\n"
        "# Both the application directory and data directory must be writable by sub2api.\n"
        "RUN mkdir -p /app/data && chown sub2api:sub2api /app /app/data\n",
        "allow the runtime user to update the container binary",
    )
    patch_text(
        upstream / "Dockerfile.goreleaser",
        'LABEL org.opencontainers.image.source="https://github.com/Wei-Shaw/sub2api"',
        f'LABEL org.opencontainers.image.source="https://github.com/{patch_repo}"',
        "release container source label",
    )
    image = f"ghcr.io/{patch_repo.lower()}:latest"
    for compose_name in ("docker-compose.yml", "docker-compose.local.yml", "docker-compose.standalone.yml"):
        compose = upstream / "deploy" / compose_name
        patch_text(
            compose,
            "    image: weishaw/sub2api:latest",
            f"    image: {image}",
            f"point {compose_name} at the sharepatch image",
        )
    docker_doc = upstream / "deploy/DOCKER.md"
    patch_all(
        docker_doc,
        "weishaw/sub2api:latest",
        image,
        "Docker documentation image reference",
    )

    gofmt_files = [
        handler_file,
        handler_wire,
        router_file,
        http_file,
        admin_user_handler,
        billing_file,
        legacy_file,
        auth_service,
        first_bind,
        update_service,
        backend / "internal/server/routes/sharepatch.go",
        backend / "internal/sharepatch/activation.go",
        backend / "internal/sharepatch/decimal.go",
        backend / "internal/sharepatch/handler.go",
        backend / "internal/sharepatch/handler_test.go",
        backend / "internal/sharepatch/ledger.go",
        backend / "internal/sharepatch/logging.go",
        backend / "internal/sharepatch/mode.go",
        backend / "internal/sharepatch/postgres_integration_test.go",
        backend / "internal/sharepatch/pools.go",
        backend / "internal/sharepatch/settlement.go",
        backend / "internal/sharepatch/store.go",
        backend / "internal/sharepatch/decimal_test.go",
        backend / "internal/service/update_service_sharepatch_test.go",
        backend / "internal/service/admin_service.go",
        backend / "internal/service/admin_account.go",
        backend / "internal/handler/admin/account_handler.go",
        openai_oauth_handler,
        account_pool_test,
    ]
    if mcp_routes.exists():
        gofmt_files.extend([mcp_routes, mcp_routes.with_name("mcp_sharepatch_test.go")])
    if batch_billing_file.exists():
        gofmt_files.extend([batch_billing_file, batch_test])
    run("gofmt", "-w", *[str(path) for path in gofmt_files], cwd=upstream)


def fix_ultrafast_locale_test(frontend: Path) -> None:
    # v0.2.23 updated both hints but left the old protocol literal in the test.
    test = frontend / "views/admin/__tests__/groupsOpenAIFast.spec.ts"
    old = '        ultrafastHint: expect.stringContaining("service_tier=ultrafast"),\n'
    if not test.is_file() or old not in test.read_text():
        return
    has_stale_assertion = False
    for locale in ("zh", "en"):
        path = frontend / f"i18n/locales/{locale}/admin/overview.ts"
        hints = re.findall(r"^[ \t]*ultrafastHint:[ \t]*(.+)$", path.read_text(), re.MULTILINE)
        if len(hints) != 1:
            fail(f"Ultra Fast help text: expected one declaration in {path}, found {len(hints)}")
        has_stale_assertion |= "service_tier=ultrafast" not in hints[0]
    if not has_stale_assertion:
        return
    # The remaining assertions already verify the supported models in each hint.
    patch_text(
        test,
        old,
        '        ultrafastHint: expect.any(String),\n',
        "align Ultra Fast localization test with upstream help text",
    )


def fix_account_homepage_layout_test(frontend: Path) -> None:
    # v0.2.25 moved the tooltip into a centered row for the group-sync button
    # (upstream a95c9e2), but its test still expects the old column alignment.
    test = frontend / "views/admin/__tests__/AccountsView.sparkShadow.spec.ts"
    view = frontend / "views/admin/AccountsView.vue"
    old = "    expect(tooltip.classes()).toEqual(expect.arrayContaining(['self-start']))\n"
    if not test.is_file() or old not in test.read_text():
        return
    layout = (
        '              <div class="flex items-center gap-1">\n'
        '                <HelpTooltip\n'
        '                  v-if="accountHomepageUrl(row)"\n'
        '                  :content="accountHomepageUrl(row)"\n'
        '                  width-class="w-max max-w-sm break-all"\n'
        '                  class="-ml-1"\n'
    )
    if layout not in view.read_text():
        return  # Older layouts still require self-start.
    if view.read_text().count(layout) != 1:
        fail("account homepage layout: expected one centered row")
    patch_text(
        test,
        old,
        "    expect(Array.from(tooltip.element.parentElement?.classList ?? [])).toEqual(expect.arrayContaining(['flex', 'items-center', 'gap-1']))\n",
        "align account homepage test with upstream centered row",
    )


def apply_frontend(upstream: Path) -> None:
    frontend = upstream / "frontend/src"
    copy_tree(ROOT / "overlay/frontend/src/sharepatch", frontend / "sharepatch")
    fix_ultrafast_locale_test(frontend)
    fix_account_homepage_layout_test(frontend)

    account_types = frontend / "types/index.ts"
    patch_text(
        account_types,
        "  confirm_mixed_channel_risk?: boolean\n"
        "}\n\nexport interface UpdateAccountRequest",
        "  confirm_mixed_channel_risk?: boolean\n"
        "  billing_pool_id?: number | null\n"
        "}\n\nexport interface UpdateAccountRequest",
        "account create billing pool type",
    )
    patch_text(
        account_types,
        "export interface OpenAICodexPATCreateRequest {\n"
        "  access_token: string\n",
        "export interface OpenAICodexPATCreateRequest {\n"
        "  access_token: string\n"
        "  billing_pool_id?: number | null\n",
        "codex PAT create billing pool type",
    )

    create_modal = frontend / "components/account/CreateAccountModal.vue"
    patch_text(
        create_modal,
        "      class=\"space-y-5\"\n"
        "    >\n"
        "      <div>\n",
        "      class=\"space-y-5\"\n"
        "    >\n"
        "      <div v-if=\"billingPools.length\" class=\"rounded-lg border border-blue-200 bg-blue-50/50 p-3 dark:border-blue-900 dark:bg-blue-900/10\">\n"
        "        <label class=\"input-label\">分摊池（创建后不可更改）</label>\n"
        "        <select v-model=\"billingPoolID\" class=\"input mt-1\">\n"
        "          <option :value=\"0\">不参与分摊</option>\n"
        "          <option v-for=\"pool in billingPools\" :key=\"pool.id\" :value=\"pool.id\">{{ pool.name }}</option>\n"
        "        </select>\n"
        "        <p class=\"input-hint\">选择后，该账号产生的 USD 用量全部计入此池；留空则只记录消费。</p>\n"
        "      </div>\n"
        "      <div>\n",
        "account create billing pool selector",
    )
    patch_text(
        create_modal,
        "import { adminAPI } from '@/api/admin'\n",
        "import { adminAPI } from '@/api/admin'\n"
        "import { sharepatchAPI, type SharepatchPool } from '@/sharepatch/api'\n",
        "account create billing pool API import",
    )
    patch_all(
        create_modal,
        "adminAPI.accounts.create(",
        "createAccountWithPool(",
        "route every account create path through the billing pool choice",
    )
    patch_text(
        create_modal,
        "const withAntigravityConfirmFlag = (payload: CreateAccountRequest): CreateAccountRequest => {\n"
        "  if (needsMixedChannelCheck(payload.platform) && antigravityMixedChannelConfirmed.value) {\n"
        "    return {\n"
        "      ...payload,\n"
        "      confirm_mixed_channel_risk: true\n"
        "    }\n"
        "  }\n"
        "  const cloned = { ...payload }\n"
        "  delete cloned.confirm_mixed_channel_risk\n"
        "  return cloned\n"
        "}\n",
        "const billingPools = ref<SharepatchPool[]>([])\n"
        "const billingPoolID = ref(0)\n"
        "const loadBillingPools = async () => {\n"
        "  try {\n"
        "    billingPools.value = await sharepatchAPI.getPools()\n"
        "  } catch {\n"
        "    billingPools.value = []\n"
        "  }\n"
        "}\n"
        "watch(() => props.show, (visible) => { if (visible) { billingPoolID.value = 0; void loadBillingPools() } })\n\n"
        "const withAntigravityConfirmFlag = (payload: CreateAccountRequest): CreateAccountRequest => {\n"
        "  const cloned = { ...payload, billing_pool_id: billingPoolID.value > 0 ? billingPoolID.value : null }\n"
        "  if (needsMixedChannelCheck(payload.platform) && antigravityMixedChannelConfirmed.value) {\n"
        "    cloned.confirm_mixed_channel_risk = true\n"
        "    return cloned\n"
        "  }\n"
        "  delete cloned.confirm_mixed_channel_risk\n"
        "  return cloned\n"
        "}\n"
        "const createAccountWithPool = (payload: CreateAccountRequest) => adminAPI.accounts.create(withAntigravityConfirmFlag(payload))\n",
        "account create billing pool payload",
    )
    patch_all(
        create_modal,
        "createAccountWithPool(withAntigravityConfirmFlag(payload))",
        "createAccountWithPool(payload)",
        "avoid duplicate account create wrapper",
    )
    patch_text(
        create_modal,
        "    await adminAPI.accounts.createOpenAICodexPAT({\n"
        "      access_token: trimmed,\n",
        "    await adminAPI.accounts.createOpenAICodexPAT({\n"
        "      access_token: trimmed,\n"
        "      billing_pool_id: billingPoolID.value > 0 ? billingPoolID.value : null,\n",
        "codex PAT create billing pool payload",
    )

    app_header = frontend / "components/layout/AppHeader.vue"
    header_summary = (
        "        <div\n"
        "          v-if=\"user && !authStore.isSimpleMode\"\n"
        "          class=\"group relative hidden items-center gap-2 rounded-xl bg-primary-50 px-3 py-1.5 dark:bg-primary-900/20 sm:flex\"\n"
        "        >\n"
        "          <span class=\"text-xs text-primary-700 dark:text-primary-300\">当期消费</span>\n"
        "          <span class=\"text-sm font-semibold text-primary-700 dark:text-primary-300\">{{ formatHeaderMoney(currentPeriodSpend) }}</span>\n"
        "          <div class=\"pointer-events-none absolute right-0 top-full mt-2 hidden w-60 rounded-lg border border-gray-200 bg-white p-3 text-xs shadow-lg group-hover:block dark:border-dark-700 dark:bg-dark-800\">\n"
        "            <div class=\"flex items-center justify-between\">\n"
        "              <span class=\"text-gray-500 dark:text-dark-400\">当期消费</span>\n"
        "              <span class=\"font-medium text-gray-900 dark:text-white\">{{ formatHeaderMoney(currentPeriodSpend) }}</span>\n"
        "            </div>\n"
        "            <div class=\"mt-2 flex items-center justify-between\">\n"
        "              <span class=\"text-gray-500 dark:text-dark-400\">当期预计分摊</span>\n"
        "              <span class=\"font-semibold text-gray-900 dark:text-white\">{{ formatHeaderCNY(expectedPeriodShare) }}</span>\n"
        "            </div>\n"
        "            <p v-if=\"!sharedBillingActive\" class=\"mt-2 border-t border-gray-100 pt-2 text-gray-500 dark:border-dark-700 dark:text-dark-400\">共享计费尚未激活</p>\n"
        "          </div>\n"
        "        </div>\n"
    )
    patch_text(
        app_header,
        "        <!-- Balance Display -->\n",
        "        <!-- Current period consumption -->\n" + header_summary + "        <!-- Balance Display -->\n",
        "add current consumption to desktop header",
    )
    patch_text(
        app_header,
        "        <!-- Balance Display -->\n        <div\n          v-if=\"user\"\n",
        "        <!-- Balance Display -->\n        <div\n          v-if=\"user && authStore.isSimpleMode\"\n",
        "keep simple-mode balance display",
    )
    mobile_header_summary = (
        "              <!-- Current consumption (mobile) -->\n"
        "              <div v-if=\"!authStore.isSimpleMode\" class=\"border-b border-gray-100 px-4 py-2 dark:border-dark-700 sm:hidden\">\n"
        "                <div class=\"flex items-center justify-between text-xs text-gray-500 dark:text-dark-400\">\n"
        "                  <span>当期消费</span><span class=\"font-semibold text-primary-600 dark:text-primary-400\">{{ formatHeaderMoney(currentPeriodSpend) }}</span>\n"
        "                </div>\n"
        "                <div class=\"mt-1 flex items-center justify-between text-xs text-gray-500 dark:text-dark-400\">\n"
        "                  <span>当期预计分摊</span><span class=\"font-semibold text-gray-800 dark:text-gray-100\">{{ formatHeaderCNY(expectedPeriodShare) }}</span>\n"
        "                </div>\n"
        "              </div>\n"
        "              <!-- Balance (simple mode only) -->\n"
        "              <div v-if=\"authStore.isSimpleMode\" class=\"border-b border-gray-100 px-4 py-2 dark:border-dark-700 sm:hidden\">\n"
    )
    patch_text(
        app_header,
        "              <!-- Balance (mobile only) -->\n              <div class=\"border-b border-gray-100 px-4 py-2 dark:border-dark-700 sm:hidden\">\n",
        mobile_header_summary,
        "add current consumption to mobile user menu",
    )
    patch_text(
        app_header,
        "import { resolveSiteBillingMode } from '@/utils/siteBillingMode'\n",
        "import { resolveSiteBillingMode } from '@/utils/siteBillingMode'\n"
        "import { sharepatchAPI, type SharepatchCurrentLine } from '@/sharepatch/api'\n"
        "import { sharepatchLog } from '@/sharepatch/logging'\n",
        "load shared billing summary in header",
    )
    patch_text(
        app_header,
        "const totalBalance = computed(() => availableBalance.value + frozenBalance.value)\n",
        "const totalBalance = computed(() => availableBalance.value + frozenBalance.value)\n"
        "const sharepatchLine = ref<SharepatchCurrentLine | null>(null)\n"
        "const sharedBillingActive = ref(false)\n"
        "const sharedBillingSummaryLoaded = ref(false)\n"
        "const currentPeriodSpend = computed(() => Number(sharepatchLine.value?.usd_usage || 0))\n"
        "const expectedPeriodShare = computed(() => sharepatchLine.value?.amount_cny ?? null)\n",
        "header shared billing summary state",
    )
    patch_all(
        app_header,
        "{{ formatHeaderMoney(currentPeriodSpend) }}",
        "{{ currentPeriodSpendDisplay }}",
        "format current header consumption",
    )
    patch_all(
        app_header,
        "{{ formatHeaderCNY(expectedPeriodShare) }}",
        "{{ expectedPeriodShareDisplay }}",
        "format current header estimate",
    )
    patch_text(
        app_header,
        "const expectedPeriodShare = computed(() => sharepatchLine.value?.amount_cny ?? null)\n",
        "const expectedPeriodShare = computed(() => sharepatchLine.value?.amount_cny ?? null)\n"
        "const currentPeriodSpendDisplay = computed(() => sharedBillingSummaryLoaded.value ? formatHeaderMoney(currentPeriodSpend.value) : '—')\n"
        "const expectedPeriodShareDisplay = computed(() => sharedBillingSummaryLoaded.value && expectedPeriodShare.value !== null ? `¥${expectedPeriodShare.value}` : '—')\n",
        "format loaded header totals",
    )
    patch_text(
        app_header,
        "function toggleMobileSidebar() {\n",
        "let sharedBillingRefreshTimer: number | undefined\n\n"
        "async function loadSharedBillingSummary() {\n"
        "  if (!user.value || authStore.isSimpleMode) {\n"
        "    sharepatchLine.value = null\n"
        "    sharedBillingSummaryLoaded.value = false\n"
        "    return\n"
        "  }\n"
        "  try {\n"
        "    const dashboard = await sharepatchAPI.getDashboard()\n"
        "    sharedBillingActive.value = dashboard.active\n"
        "    const userID = Number(user.value.id)\n"
        "    const pool = dashboard.pools.find((entry) => entry.pool.is_default) ?? dashboard.pools[0]\n"
        "    sharepatchLine.value = pool?.current?.lines?.find((line) => line.user_id === userID) ?? null\n"
        "    sharedBillingSummaryLoaded.value = true\n"
        "  } catch (error) {\n"
        "    sharepatchLog.debug('header shared billing summary unavailable', { error_type: error instanceof Error ? error.name : typeof error })\n"
        "  }\n"
        "}\n\n"
        "function toggleMobileSidebar() {\n",
        "header shared billing summary polling",
    )
    patch_text(
        app_header,
        "onMounted(() => {\n  document.addEventListener('click', handleClickOutside)\n})\n",
        "onMounted(() => {\n"
        "  document.addEventListener('click', handleClickOutside)\n"
        "  void loadSharedBillingSummary()\n"
        "  sharedBillingRefreshTimer = window.setInterval(() => void loadSharedBillingSummary(), 60_000)\n"
        "})\n\n"
        "watch([() => user.value?.id, () => authStore.isSimpleMode], () => {\n"
        "  void loadSharedBillingSummary()\n"
        "})\n",
        "refresh header shared billing summary",
    )
    patch_text(
        app_header,
        "onBeforeUnmount(() => {\n  document.removeEventListener('click', handleClickOutside)\n})\n",
        "onBeforeUnmount(() => {\n"
        "  document.removeEventListener('click', handleClickOutside)\n"
        "  if (sharedBillingRefreshTimer !== undefined) window.clearInterval(sharedBillingRefreshTimer)\n"
        "})\n",
        "clean up header summary refresh timer",
    )
    patch_text(
        app_header,
        "import { ref, computed, onMounted, onBeforeUnmount } from 'vue'\n",
        "import { ref, computed, onMounted, onBeforeUnmount, watch } from 'vue'\n",
        "watch current header user",
    )

    router = frontend / "router/index.ts"
    shared_billing_route = (
        "  {\n    path: '/shared-billing',\n"
        "    name: 'SharedBilling',\n"
        "    component: () => import('@/sharepatch/SharepatchView.vue'),\n"
        "    meta: { requiresAuth: true, requiresAdmin: false, title: 'Shared Billing' }\n"
        "  },\n"
        "  {\n    path: '/keys',\n"
    )
    patch_text(
        router,
        "  {\n    path: '/keys',\n",
        shared_billing_route,
        "shared billing route",
    )
    patch_text(
        router,
        "  // Check admin requirement\n",
        "  const sharepatchDisabledPaths = [\n"
        "    '/purchase', '/orders', '/subscriptions', '/redeem', '/batch-image', '/docs/batch-image', '/payment/qrcode',\n"
        "    '/admin/orders', '/admin/subscriptions', '/admin/redeem', '/admin/promo-codes'\n"
        "  ]\n"
        "  if (sharepatchDisabledPaths.some((path) => to.path === path || to.path.startsWith(`${path}/`))) {\n"
        "    next('/shared-billing')\n"
        "    return\n"
        "  }\n\n"
        "  // Check admin requirement\n",
        "redirect legacy billing routes to shared billing",
    )
    feature_guard_test = frontend / "router/__tests__/feature-access.spec.ts"
    for old, new, label in [
        ("runGuard({ requiresPayment: true }, '/purchase')", "runGuard({ requiresPayment: true }, '/feature')", "preserve payment flag guard test"),
        ("['payment', { requiresPayment: true }, '/purchase']", "['payment', { requiresPayment: true }, '/feature']", "preserve payment flag failure test"),
        ("['subscription', { requiresSubscription: true }, '/subscriptions']", "['subscription', { requiresSubscription: true }, '/feature']", "preserve subscription flag failure test"),
    ]:
        patch_text(feature_guard_test, old, new, label)
    patch_all(
        feature_guard_test,
        "runGuard({ requiresSubscription: true }, '/subscriptions')",
        "runGuard({ requiresSubscription: true }, '/feature')",
        "test subscription guard independently of hidden route",
    )
    patch_text(
        feature_guard_test,
        "describe('feature route guard', () => {\n",
        "describe('shared billing legacy routes', () => {\n"
        "  beforeAll(async () => {\n"
        "    await import('@/router')\n"
        "  })\n"
        "  it.each(['/purchase', '/orders', '/subscriptions', '/redeem', '/batch-image', '/docs/batch-image', '/payment/qrcode', '/admin/orders', '/admin/subscriptions', '/admin/redeem', '/admin/promo-codes'])('redirects %s to the shared billing page', async (path) => {\n"
        "    authStore.isAuthenticated = true\n"
        "    const { navigation, next } = runGuard({}, path)\n"
        "    await navigation\n"
        "    expect(next).toHaveBeenCalledWith('/shared-billing')\n"
        "  })\n"
        "})\n\n"
        "describe('feature route guard', () => {\n",
        "sharepatch route guard regression tests",
    )
    user_dashboard = frontend / "views/user/DashboardView.vue"
    patch_text(
        user_dashboard,
        "    <div class=\"space-y-6\">\n",
        "    <div class=\"space-y-6\">\n      <SharepatchPanel />\n",
        "shared billing dashboard panel",
    )
    patch_text(
        user_dashboard,
        "import AppLayout from '@/components/layout/AppLayout.vue'; import LoadingSpinner",
        "import AppLayout from '@/components/layout/AppLayout.vue'; import SharepatchPanel from '@/sharepatch/SharepatchPanel.vue'; import LoadingSpinner",
        "shared billing dashboard import",
    )
    patch_text(
        user_dashboard,
        '<UserDashboardStats :stats="stats" :balance="user?.balance || 0" :is-simple="authStore.isSimpleMode" :platform-quotas="platformQuotas" />',
        '<UserDashboardStats :stats="stats" :balance="user?.balance || 0" :is-simple="authStore.isSimpleMode" :hide-balance="true" :platform-quotas="platformQuotas" />',
        "hide internal meter balance from dashboard",
    )

    dashboard_stats = frontend / "components/user/dashboard/UserDashboardStats.vue"
    patch_text(
        dashboard_stats,
        "    <div v-if=\"!isSimple\" class=\"card p-4\">",
        "    <div v-if=\"!isSimple && !hideBalance\" class=\"card p-4\">",
        "hide meter balance card",
    )
    patch_text(
        dashboard_stats,
        "  isSimple: boolean\n  platformQuotas?: PlatformQuotaItem[] | null\n",
        "  isSimple: boolean\n  hideBalance?: boolean\n  platformQuotas?: PlatformQuotaItem[] | null\n",
        "dashboard hide balance prop",
    )
    profile_info = frontend / "components/user/profile/ProfileInfoCard.vue"
    patch_text(
        profile_info,
        '              <div\n                data-testid="profile-overview-metric-balance"',
        '              <div\n                v-if="!hideBalance"\n                data-testid="profile-overview-metric-balance"',
        "hide the internal meter on user profile",
    )
    patch_text(
        profile_info,
        "  user: User | null\n",
        "  user: User | null\n  hideBalance?: boolean\n",
        "profile hide balance prop",
    )
    profile_view = frontend / "views/user/ProfileView.vue"
    patch_text(
        profile_view,
        "        :user=\"user\"\n",
        "        :user=\"user\"\n        :hide-balance=\"true\"\n",
        "hide internal meter on profile page",
    )

    user_create = frontend / "components/admin/user/UserCreateModal.vue"
    remove_text(
        user_create,
        "        <div>\n          <label class=\"input-label\">{{ t('admin.users.columns.balance') }}</label>\n          <input v-model=\"form.balance\" type=\"number\" step=\"any\" class=\"input\" />\n        </div>\n",
        "remove initial balance adjustment from admin user creation",
    )
    patch_text(
        user_create,
        'class="grid grid-cols-1 sm:grid-cols-2 gap-4"',
        'class="grid grid-cols-1 gap-4"',
        "expand the remaining admin concurrency field",
    )
    patch_text(
        user_create,
        "const form = reactive({ email: '', password: '', username: '', notes: '', role: 'user' as 'user' | 'admin', balance: '', concurrency: 1, rpm_limit: 0 })",
        "const form = reactive({ email: '', password: '', username: '', notes: '', role: 'user' as 'user' | 'admin', concurrency: 1, rpm_limit: 0 })",
        "remove initial balance form state",
    )
    patch_text(
        user_create,
        "    const { balance: rawBalance, ...rest } = { ...form }\n"
        "    const balance = String(rawBalance).trim()\n"
        "    const payload: typeof rest & { balance?: number } = { ...rest }\n"
        "    if (balance !== '') {\n"
        "      payload.balance = Number(balance)\n"
        "    }\n",
        "    const payload = { ...form }\n",
        "remove initial balance payload from admin user creation",
    )
    patch_text(
        user_create,
        "{ email: '', password: '', username: '', notes: '', role: 'user', balance: '', concurrency: 1, rpm_limit: 0 }",
        "{ email: '', password: '', username: '', notes: '', role: 'user', concurrency: 1, rpm_limit: 0 }",
        "remove initial balance reset state",
    )

    users_view = frontend / "views/admin/UsersView.vue"
    patch_text(
        users_view,
        "              <button\n                @click.stop=\"handleDeposit(row)\"",
        "              <button\n                v-if=\"false\"\n                @click.stop=\"handleDeposit(row)\"",
        "hide admin balance top-up entry",
    )
    for anchor, label in [
        ("              <!-- Deposit -->\n", "hide row balance adjustment menu"),
        ("              <!-- Withdraw -->\n", "hide row balance withdrawal menu"),
        ("              <!-- Balance History -->\n", "hide row balance history menu"),
    ]:
        start = users_view.read_text().find(anchor)
        if start >= 0:
            end = users_view.read_text().find("\n\n", start)
            if end < 0:
                fail(f"{label}: end anchor missing in {users_view}")
            block = users_view.read_text()[start:end + 2]
            users_view.write_text(users_view.read_text().replace(block, "", 1))
    remove_text(
        users_view,
        "  { key: 'balance', label: t('admin.users.columns.balance'), sortable: true },\n",
        "hide internal meter column from admin user table",
    )
    patch_text(
        users_view,
        "<UserBalanceModal :show=\"showBalanceModal\"",
        "<UserBalanceModal v-if=\"false\" :show=\"showBalanceModal\"",
        "hide admin balance adjustment modal",
    )
    patch_text(
        users_view,
        "<UserBalanceHistoryModal :show=\"showBalanceHistoryModal\"",
        "<UserBalanceHistoryModal v-if=\"false\" :show=\"showBalanceHistoryModal\"",
        "hide admin balance history modal",
    )

    sidebar = frontend / "components/layout/AppSidebar.vue"
    for old, new, label in [
        ("const flagPayment = makeSidebarFlag(FeatureFlags.payment)", "const flagPayment = () => false", "hide payment navigation"),
        ("const flagSubscription = makeSidebarFlag(FeatureFlags.subscription)", "const flagSubscription = () => false", "hide subscription navigation"),
        ("const flagBatchImageAccess = () => canUseBatchImage.value", "const flagBatchImageAccess = () => false", "hide batch image navigation"),
        ("const flagAffiliate = makeSidebarFlag(FeatureFlags.affiliate)", "const flagAffiliate = () => false", "hide affiliate transfer navigation"),
        ("const flagAdminPayment = () => adminSettingsStore.paymentEnabled", "const flagAdminPayment = () => false", "hide admin payment navigation"),
    ]:
        patch_text(sidebar, old, new, label)
    patch_text(
        sidebar,
        "const { canUseBatchImage, refreshBatchImageAccess } = useBatchImageAccess()",
        "const { refreshBatchImageAccess } = useBatchImageAccess()",
        "remove unused batch-image navigation state",
    )
    patch_text(
        sidebar,
        "  if (withDashboard) {\n    items.push({ path: '/dashboard', label: t('nav.dashboard'), icon: DashboardIcon })\n  }\n  items.push(\n",
        "  if (withDashboard) {\n    items.push({ path: '/dashboard', label: t('nav.dashboard'), icon: DashboardIcon })\n  }\n"
        "  items.push({ path: '/shared-billing', label: '共同账单', icon: CreditCardIcon })\n"
        "  items.push(\n",
        "shared billing navigation",
    )
    patch_text(
        sidebar,
        "{ path: '/redeem', label: t('nav.redeem'), icon: GiftIcon, hideInSimpleMode: true },",
        "{ path: '/redeem', label: t('nav.redeem'), icon: GiftIcon, hideInSimpleMode: true, featureFlag: () => false },",
        "hide balance redemption navigation",
    )
    patch_text(
        sidebar,
        "    { path: '/admin/redeem', label: t('nav.redeemCodes'), icon: TicketIcon, hideInSimpleMode: true },",
        "    { path: '/admin/redeem', label: t('nav.redeemCodes'), icon: TicketIcon, hideInSimpleMode: true, featureFlag: () => false },",
        "hide admin redemption navigation",
    )
    patch_text(
        sidebar,
        "    { path: '/admin/promo-codes', label: t('nav.promoCodes'), icon: GiftIcon, hideInSimpleMode: true },",
        "    { path: '/admin/promo-codes', label: t('nav.promoCodes'), icon: GiftIcon, hideInSimpleMode: true, featureFlag: () => false },",
        "hide promo navigation",
    )
    patch_text(
        sidebar,
        "    { path: '/admin/dashboard', label: t('nav.dashboard'), icon: DashboardIcon },\n",
        "    { path: '/admin/dashboard', label: t('nav.dashboard'), icon: DashboardIcon },\n"
        "    { path: '/shared-billing', label: '共同账单', icon: CreditCardIcon },\n",
        "admin shared billing navigation",
    )

    quick_actions = frontend / "components/user/dashboard/UserDashboardQuickActions.vue"
    patch_text(
        quick_actions,
        '<button v-if="canUseBatchImage" @click="router.push(\'/batch-image\')"',
        '<button v-if="false && canUseBatchImage" @click="router.push(\'/batch-image\')"',
        "hide batch image dashboard action",
    )
    patch_text(
        quick_actions,
        '<button @click="router.push(\'/redeem\')"',
        '<button v-if="false" @click="router.push(\'/redeem\')"',
        "hide balance redemption dashboard action",
    )
    sidebar_test = frontend / "components/layout/__tests__/AppSidebar.spec.ts"
    patch_text(
        sidebar_test,
        "expect(componentSource).toContain('const flagSubscription = makeSidebarFlag(FeatureFlags.subscription)')",
        "expect(componentSource).toContain('const flagSubscription = () => false')",
        "update subscription navigation regression expectation",
    )


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--upstream", required=True, type=Path)
    parser.add_argument("--upstream-sha", required=True)
    parser.add_argument("--patch-repo", default=None)
    args = parser.parse_args()
    upstream = args.upstream.resolve()
    actual_sha = run("git", "rev-parse", "HEAD", cwd=upstream)
    if actual_sha != args.upstream_sha:
        fail(f"checkout SHA is {actual_sha}; expected exactly {args.upstream_sha}")
    patch_repo = args.patch_repo or infer_github_repo()
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", patch_repo):
        fail(f"invalid GitHub owner/repository: {patch_repo!r}")
    apply_backend(upstream, patch_repo)
    apply_frontend(upstream)
    print(f"overlay applied to {actual_sha} for {patch_repo}")


if __name__ == "__main__":
    main()
