# sub2api-sharepatch

此仓库为 Sub2API 上游正式版维护共享账单、Codex 教程定制与账号概览。Push、PR CI、定时和手动发布都会解析上游最新正式 Release 的 tag 与 commit SHA，并在一次运行中固定使用该 SHA 完成检出、补丁应用、测试和构建。默认分支 `master` 的 push 在 CI 全部通过后自动正式发布，直接复用本次验证的更新包和 Docker 构建目录；其它分支、PR 及手动 CI 只验证，不发布。

CI 与发布使用该固定提交的 `backend/go.mod` 指定的 Go 版本；源码 Docker 构建保留上游的 Go 镜像版本，避免上游升级工具链后旧版本补丁阻断发布。

共享账单保持 `standard` 计费模式，并按共享账号组划分成多个分摊池。每个上游账号在创建或数据库首次迁移时确定归属 0 个或 1 个池，归属此后不变。归入某池的账号产生的全部余额扣费 USD 用量，只进入该池当前周期的分母；没有池归属的账号仍记录消费流水，但不参加任何均摊。全部用户自动参加所有池，池暂不支持停用或删除。

每个池独立保存 CNY 总额、分摊模式和手动结算周期。结算只固化本池账单，新周期继承本池的总额和模式。账单用于线下收款，不触发充值渠道或 CNY 余额扣款。网页更新指向本仓库的正式 Release，Docker 镜像发布到本仓库的 GHCR。

## 共同账单的分摊模式

管理员可在「管理员结算」右侧切换本池的计费模式。切换后立即保存，成员刷新页面即可查看。新建池和升级前已有的池默认使用线性模式。

- **线性**按本池 USD 用量占比分摊整期总额。表格最右侧的淡色「非线性试算」列供全体成员对照，结算仍使用线性金额。全池用量为零时，结算按在册人数均分。
- **非线性**将试算结果作为「预估总均摊」，「预估已消费」按每人预估总均摊金额乘以已过时长比例，四舍五入到分。「用量占比」仍按 USD 计算，金额下方另列分币前的费用占比。全池用量为零且总额大于零时，管理员需核对用量或调整总额，系统会阻止结算。

非线性算法 `nonlinear_v1` 先合并管理员外部等价用量，再计算有用量成员的人均用量。低于人均 1.4 倍的成员按曲线加价，加价总额用于抵扣超过分界点的用量，超出部分最多减免 50%。达到上限时按比例缩减加价，无人超过分界点则沿用线性分摊。零用量成员不承担费用。两种模式均按最大余数法分配整数分，同余数按用户 ID 排序。结算时锁定模式、算法参数、用量和金额，后续切换不改变历史账单。

线性模式的「预估已消费」按用量占比、时间比例和周期总额相乘后取整。两种模式都按账单时区推算下月同日同刻，下月无同日则取最后一日，参照 [Google Play 官方规则](https://developer.android.com/google/play/billing/lifecycle/subscriptions#renewals)。时间比例最高 100%，达到预计结束后两列完全一致。全池用量为零时预估金额显示「—」。点击刷新更新数据时间、用量与折算值。手动结算使用结算时的用量分摊整期总额，不做时间折算。

## OpenAI 外部用量（可选）

在共同账单的「账号概览」中，管理员可为已分池且带 ChatGPT 账号 ID 的 OpenAI OAuth 账号勾选「非 CLI 用量计入管理员」。新增和现有账号默认都关闭，与是否向成员展示无关。同一 ChatGPT 订阅只允许绑定一条账号记录。首次开启从本池当前周期开始的 UTC 日期算起。关闭会暂停同步与分摊，重开沿用原账本并补算暂停期间。

外部用量只从 `/backend-api/wham/usage/daily-token-usage-breakdown` 读取，使用账号 OAuth 和代理。服务启动、开启账号、每两小时和结算前都会尝试同步。每个账号每次用一次请求获取整个未核对区间，按 UTC 日统计到昨天为止。接口的 `percent` 数值随查询区间归一化，只在同一份响应内取比例，不能把不同响应的数值累加或相减。

每日按 `product_surface_usage_values` 汇总，`cli` 以外的来源都计入外部用量。用有本地扣费的完整 UTC 日校准单价。外部用量折算 USD = 匹配日的本地实扣 USD 合计 × 区间内非 CLI 权重合计 ÷ 匹配日的 CLI 权重合计。计算使用实扣金额，已包含渠道折扣。仅调整本池 ID 最小的在用管理员的分摊权重，不写用户余额和请求流水。

结算当天未结束的 UTC 日留给下期。若在 UTC 日中途开期，首日的外部用量归本期，首日的部分扣费不参与单价校准。首次开启按同样规则从当期起始日计算。日内结算、上游归类及数据延迟可能带来误差。对含期初用量的账期，先逐用户核对期初数与按 8 位小数汇总的历史扣费，全部吻合才从日志还原对应账号和 UTC 日的用量。

日期缺失、客户端与模型合计不符、没有可校准的完整日期或对账失败时保留本期上次可信估值，并在账号概览和共同账单中显示原因。旧版日账只保留历史数据，升级后首次成功同步会直接替换旧估值。结算前为本池预留最多 8 秒同步，仍有账号无法换算时需管理员确认；没有本期估计值的部分暂不计入。

管理员确认估计结算后，未完成换算的账号保留未核对周期，记录已计入的外部金额。后续同步用覆盖这些周期的单价重新换算，再减去已计入金额。例如先计入 25 美元，补齐后换算为 30 美元，后期只补 5 美元。负向差额抵至零后结转。无在用管理员时推迟计入。新周期清空显示用的旧估计值，历史账单保持不变。升级前没有保存过的估计值需等首次成功换算后才可用。

## 多池与已有数据升级

管理员可在共同账单页面新建池并设置首期 CNY 总额。新池从创建时开始第一个周期，全部用户自动参加；只有归入新池的上游账号产生的用量才进入新池。创建上游账号时可在“分摊池”下拉框中选择一个池或“不参与分摊”，创建后归属不可修改。归属通过账号插入事务中的数据库触发器写入独立映射表，不能只靠前端校验。

从单池版本升级时，应先停止旧实例，再启动本版本执行 `003_billing_pools` 迁移。迁移会暂停短暂的用户与计费写入，创建默认的 GPT 池，把所有已有周期和最终账单整体迁入该池，并把当前周期各用户的余额差保存为 GPT 池期初用量。所有已有账号在该次迁移中归入 GPT 池；既有无归属账号不会被追回。升级后的余额扣费仍在原统一计费事务内完成，同时按账号归属写入新池当前周期。新流水只记录实际扣减余额的最终 USD 金额，不重复计算模型价格。

## 本地应用补丁

本地可用解析器获取最新正式 Release 的 tag 和 commit SHA，再检出该提交：

```sh
UPSTREAM_RELEASE_INFO="$(python3 scripts/resolve-upstream.py)"
UPSTREAM_RELEASE_TAG="$(printf '%s\n' "$UPSTREAM_RELEASE_INFO" | awk -F= '$1 == "upstream_tag" {print $2}')"
UPSTREAM_RELEASE_SHA="$(printf '%s\n' "$UPSTREAM_RELEASE_INFO" | awk -F= '$1 == "upstream_sha" {print $2}')"
printf 'Using upstream release %s (%s)\n' "$UPSTREAM_RELEASE_TAG" "$UPSTREAM_RELEASE_SHA"
git clone https://github.com/Wei-Shaw/sub2api.git ../sub2api-upstream
git -C ../sub2api-upstream checkout --detach "$UPSTREAM_RELEASE_SHA"

python3 scripts/apply-overlay.py \
  --upstream ../sub2api-upstream \
  --upstream-sha "$UPSTREAM_RELEASE_SHA" \
  --patch-repo TeacherLi07/sub2api-sharepatch
python3 scripts/apply-codex-customizations.py \
  --upstream ../sub2api-upstream \
  --upstream-sha "$UPSTREAM_RELEASE_SHA"

cd ../sub2api-upstream/backend/cmd/server
go run -mod=mod github.com/google/wire/cmd/wire
```

两个脚本都要求明确传入 SHA，并拒绝工作树 SHA 不匹配的源码。只对干净的临时检出应用共享账单与教程定制，最后生成 Wire。只需要共享账单功能时，只运行 `apply-overlay.py`。锚点缺失、歧义或补丁冲突会阻断构建；`.work/` 是本地测试数据，不会提交到补丁仓库。

### 账号概览

共同账单页面提供可滚动、分页的只读账号小窗，展示账号标识、分摊池归属、容量、状态、用量窗口和最近使用。归属池的账号显示池名称，未归属账号显示“不参与分摊”；普通成员只看到已展示账号，管理员仍可看到隐藏账号及其归属。用量窗口优先读取已有采样和缓存；Codex 缺少采样或上游判定需要更新时，复用上游非强制补采逻辑与冷却（当前为每账号 10 分钟，失败也冷却），同进程成员的同账号并发补采合并。新鲜的完整采样直接返回，刷新参数不能强制探测；补采不触发额度自动重置通知，其它平台仍只读已有数据，不提供修改账号或重置额度的入口。容量统计无法读取时显示「—」，不会当成零使用。用量采样有时间戳时显示记录时间，无可用数据时明确提示。账号概览独立加载，失败不影响账单。每次概览请求补采最多并发 4 个，补采等待上限 15 秒，失败保留旧采样并提示用量暂不可用。冷却为上游进程内缓存，服务重启会清空，多实例不共享。

管理员在此小窗中可以逐个控制账号是否展示，设置保存在数据库并对所有用户生效。默认全部显示，后续新增账号也默认显示；管理员始终能看到隐藏账号并重新显示。普通用户接口在服务端先过滤隐藏账号再分页，且只返回展示所需字段，不返回凭据、代理、内部错误信息或完整账号配置。

### Codex 账户池额度恢复 PR

PR #9024 本身保留，sharepatch 不再接入或打包此 PR：CI、本地标准应用流程及发布构建均不应用它，发布元数据的 `codex_pool_quota_patch` 为 `null`。仓库中的固定 diff、来源 manifest、独立应用脚本及[旧接入记录](docs/codex-pool-quota-2026-11-25.md)仅保留供历史追溯，不属于当前构建流程。上游自身已有的行为保持跟随上游。

补丁修订号为 `23`，当前适配正式版 `v0.2.32`（`998890b2d8841464191cea06a297b27d39adb2f6`），对应 `v0.2.32-share.23`。此前上游兼容性审查见 [v0.2.27 审查记录](docs/upstream-audit-2026-12-03.md)、[v0.2.20–v0.2.23 审查](docs/upstream-audit-2026-11-18.md) 和 [v0.2.15–v0.2.20 审查](docs/upstream-audit-2026-11-07.md)。

### Codex 使用教程配置

Codex 教程定制与共享账单 overlay 分开放置、分别应用。OpenAI 分组的“使用密钥”教程只显示“Codex CLI (WebSocket)”入口，并默认启用该配置。教程模板位于 [`customizations/codex/frontend/src/sub2apiCodex/codexWebsocketConfig.ts`](customizations/codex/frontend/src/sub2apiCodex/codexWebsocketConfig.ts)，模型默认值和配置文本可直接编辑；模板启用 `api_key_model_discovery = true`，Codex 会从 API 端点获取最新模型列表，前端不再提供本地模型目录下载。CI 与发布流程依次应用 overlay 与教程定制。

配置内容、模型目录来源和修改方法见 [Codex 配置说明](docs/codex-configuration.md)。

默认模型继续由模板统一配置，CC Switch 导入同步使用该值。v0.2.20 起保留上游 API Key 默认认证、图片扩展认证头和 CC Switch 的 JSON 配置载荷；WebSocket 教程包含实时联网搜索，沙箱联网使用新版 `[sandbox_workspace_write] network_access = true`，并仅在 API Key 模式启用图片生成功能。手动选择 legacy 模式时仍生成 `auth.json`，不启用 API Key 图片功能。

## 首次启用

补丁迁移创建后，服务处于待激活状态：管理员仍可登录查看迁移预览，网关计费请求会暂停。上线前先停止旧实例，等在途请求与异步使用日志完成，暂停使用日志清理并备份数据库。管理员选择带时区的周期起始时间和 CNY 总额，检查回填日志与阻断项，再确认日志完整性后激活。

启用后余额由数据库触发器保护：只有统一、带请求幂等键的主计费事务可以降低余额；其它余额写入失败。已消费用户不能删除，但可以禁用。每次结算会固定当期余额边界和全员账单，并在同一事务中创建下一周期。账单会保留邮箱快照，后续改名或软删除不会改写历史。

首次迁移仅能基于现存余额计费日志回填。日志完整性、旧实例已停机、清理任务已暂停等条件必须由部署管理员结合真实数据库与备份核实；预览会列出数据库可识别的冻结余额、有效订阅、未结清批量图片任务、清理任务以及已删除用户日志等阻断项。

## 诊断日志

后端插件日志写入标准错误，使用 `SHAREPATCH_LOG_LEVEL=debug|info|warn|error` 设置等级，默认 `info`。前端日志默认 `info`，可在浏览器控制台运行 `localStorage.setItem('sharepatch.log_level', 'debug')` 后刷新页面启用详细记录；也支持 `info`、`warn`、`error` 和 `silent`。日志记录插件操作状态、预览阻断代码与异常类型，不记录账单成员明细或结算幂等键。

## Docker 更新

使用现有 PostgreSQL、Redis、环境变量与数据卷配置，只把应用镜像改为：

```yaml
image: ghcr.io/teacherli07/sub2api-sharepatch:latest
```

然后执行 `docker compose pull sub2api && docker compose up -d sub2api`。发布工作流在所有测试、镜像运行检查和 Release 附件校验成功后才推进 Linux/amd64 的 `latest` 标签。指定版本时，将镜像标签换成目标 Release 的完整 tag，例如 `v0.2.11-share.3`。

### 网页更新与目录权限

网页更新会在容器内的程序目录 `/app` 创建 `.sub2api-update-*` 临时目录，下载并校验目标平台的 Release 更新包，再通过重命名备份、替换 `/app/sub2api`。服务以 `sub2api` 用户运行，因此 `/app` 目录需要归该用户所有；仅给二进制文件设置属主不足以创建临时目录或重命名文件。源码构建补丁为 `/app` 和 `/app/data` 设置 `sub2api:sub2api` 属主；发布镜像采用上游 `Dockerfile.goreleaser`，沿用其 `/app` 权限配置。

`v0.2.8-share.3` 和 `v0.2.11-share.3` 的已发布镜像缺少 `/app` 目录的属主设置。如果网页更新返回 500 `internal error`，在宿主机的 Compose 部署目录查看后端日志：

```sh
docker compose logs --since 10m --tail 300 sub2api
```

若日志包含 `failed to create temp dir: mkdir /app/.sub2api-update-...: permission denied`，可修复现有容器：

```sh
docker compose exec -u 0 sub2api chown sub2api:sub2api /app
```

修正权限后可直接重试网页更新，更新成功后按页面提示重启服务。这里的 `/app` 是容器内目录；该命令只调整目录自身的属主。

网页更新后的二进制和上述权限修正保存在当前容器的可写层，容器重建后会恢复到 Compose 指定的镜像内容。Docker 部署建议通过拉取、重建目标版本的应用镜像完成持久更新；网页更新后也应同步 Compose 中的镜像标签，以便后续重建使用目标版本。

## 发布产物与重试

发布范围固定为 `linux/amd64`。Release tag 和镜像版本标签保持 `v<上游版本>-share.<补丁修订>`；更新包文件名使用不带 `v` 的版本号，例如 `sub2api_0.2.11-share.4_linux_amd64.tar.gz`。旧版网页更新按平台匹配附件，仍可识别新文件名；历史 Release 附件保持原样。

`ci.yml` 在默认分支 push 的验证成功后调用 `release.yml`，传递本次固定的上游 tag、SHA、版本及 artifact 名称，不会再次解析上游或重跑测试、编译。`release.yml` 保留每日定时及手动入口；这两种入口先检查已有 Release，确需构建时调用同一个 `verify.yml` 并行验证流程。手动发布默认选择隔离预发布，选择 `release` 才正式发布。所有正式发布共用串行发布锁，全部测试与实际镜像检查成功后才上传 Release、推进 latest。

发布 tag 与补丁 commit 一一对应。同一上游版本有新的补丁提交要正式发布时，必须递增 `PATCH_REVISION`；自动发布不会覆盖指向另一提交的已有 tag，重跑相同提交可按既有完整性检查复用发布。验证产物保留 7 天，通过 tar 传递以保留可执行权限；过期后需要重新运行完整 CI。

前端和后端在工作流中各构建一次。`scripts/build-release-assets.py` 校验版本与上游 SHA，生成更新包、元数据和 SHA256 清单，再从已校验的更新包提取二进制生成最小 Docker 构建目录。镜像使用上游 `Dockerfile.goreleaser` 打包这份程序，并包含入口脚本、定价资源与 PostgreSQL 备份工具。发布前通过实际容器检查程序版本、二进制和定价文件哈希、运行用户、更新目录创建与文件重命名权限，以及 `pg_dump`、`psql` 可执行性。

镜像检查通过后先推送独立的 `build-<run_id>-<attempt>` 候选标签，把镜像 digest 写入 `release-metadata.json` 并重算校验清单。随后创建或恢复草稿 Release，上传完整附件并重新校验，生成版本镜像标签，再发布 Release。正式发布最后按元数据中记录的 digest 推进镜像 `latest`，成功后才推进网页更新的 latest Release。预发布使用独立的 `-preview.<run_id>.<attempt>` 版本，不推进 latest。

重试只有在已发布 Release 的附件、校验值、源码提交和镜像 digest 记录完整时才跳过构建；跳过构建后仍会执行正式版本的 latest 推进，恢复上次失败的推进步骤。草稿和不完整的可修改 Release 会重新构建并补齐附件。遇到源码提交冲突、API 权限或网络错误会明确失败；不完整的不可变 Release 需要增加 `PATCH_REVISION` 发布新版本。完整 Release 的附件不会被重写，较旧版本不会覆盖较新的 latest。

GitHub 与 GHCR 的 latest 更新无法跨服务原子提交，因此两步之间仍可能有短暂差异；两个更新渠道均只指向已经完成校验的产物，失败后可重跑工作流恢复。

## 验证

CI 与发布共用 `verify.yml`：对上游源码应用补丁后，将相同的临时检出分发给独立 runner，并行运行 Go 单元测试、PostgreSQL 集成测试及前端类型检查、Vitest 和生产构建。每种 Go build tag 各分成普通包组及三个 `internal/service` 分片，共 8 个 Go job，每个 job 使用独立 PostgreSQL。普通包组保留 `service` 的子包；大包按 `go test -list` 实际列出的顶层测试名称进行稳定哈希分片，子测试跟随父测试，Example 和 Fuzz 种子也完整保留。不改变上游业务包结构，不移除两种 tag 下的原有覆盖。

前端完整 Vitest 测试与类型检查、生产构建分别在独立 job 并行执行。`scripts/build-frontend.py` 保留完整的上游 `pnpm run build`，包括 i18n 回归、`vue-tsc -b` 和 Vite 插件的检查；仅当 `typecheck` 与 `build` 两条命令均与已核实的组合完全一致时，省去重复的 `vue-tsc --noEmit`。上游修改任一命令时，自动恢复单独的 `pnpm run typecheck` 再执行构建，避免后续新增检查被漏掉。

前端构建完成后即可与 Go、前端测试并行编译 Linux/amd64 更新包、打包容器并检查实际镜像的运行权限与资源。最终 `complete` job 必须收到源码准备、全部 Go 分片、前端完整测试、类型检查与构建、镜像打包检查五组成功结果，才向 CD 输出 artifact；任一失败、跳过或取消均不能通过。发布端重新校验产物的补丁提交、上游 SHA、版本、附件及二进制哈希，再打包并检查最终候选镜像。当前发布产物面向 Ubuntu/Linux x64。发布版本格式为 `v<上游版本>-share.<PATCH_REVISION>`；`release-metadata.json` 记录上游 tag、commit、补丁 commit、未接入 Codex 额度 PR 的标记、二进制 SHA256 和发布镜像 digest。

本地 PostgreSQL 生命周期测试通过 `SHAREPATCH_TEST_DATABASE_URL` 启用，例如：

```sh
cd backend
SHAREPATCH_TEST_DATABASE_URL='postgres://postgres:postgres@127.0.0.1:5432/postgres?sslmode=disable' \
  go test -tags=integration ./internal/sharepatch -run TestPostgresLifecycleAndGuards -count=1
```
