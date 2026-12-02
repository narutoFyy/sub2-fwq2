# 官方 main 合并与 GPT-6.2 默认支持验收

日期：2026-12-01（America/Los_Angeles）。执行模式：state-main，线性任务，未使用子代理。

本页保留本地合并阶段的验收快照。用户后续授权的生产部署、旧账号补齐及当前线上状态见 [生产部署验收](production-gpt62-20261201.md)。

## 交付范围

- 本地分支：`sync/official-main-gpt62-20261201`。
- 安全快照：`26ab9e17d`，保存原有 21 个未提交文件，506 行新增、155 行删除。
- 官方目标：`Wei-Shaw/sub2api` 的 `ce3a27912e00687172ec83e10abd738154bd5593`，以本次执行 fetch 的 main 为准。
- 完整合并官方 main，解决 16 个冲突文件；未推送、未部署、未修改生产账号、未进行付费上游调用。
- 编译版本：0.2.26；该版本号不表示生产已升级。

## 用户可见结果

新建及 Codex session 导入流程的默认 OpenAI 模型白名单包含 `gpt-6.2-sol`、`gpt-6.2-astra`；模型目录、转发识别、推理强度、提示词和定价随官方实现合并。Vue 组件测试检查实际提交的导入参数；后端导入测试验证白名单保留、模型原样映射、可参与模型支持判断，同时继续拒绝未选择模型。

已有账号持久化的旧白名单不会自动补齐。人工模型限制保持不变，旧账号需要在账号模型设置中显式增加模型；真实上游账号是否拥有模型权限未验证。CC Switch 既有客户端默认模型不在本次调整范围。

## 定制兼容处理

- 保留返利、体验金、图片余额冻结、模型雷达、低成本探测、OAuth 监控、内容审计、多分组与原有账号代理绑定等定制路径。
- 官方新增批量结算对含余额扣费的批次，在同一去重事务内逐条复用定制结算逻辑，保留过期体验金回收、邀请奖励、每条余额结果与幂等；其他批次保留官方聚合路径。含余额批次因此保留更多逐条 SQL 操作，本次未做性能负载测试。
- 主分组及附加分组均传递官方 ultrafast/privacy 字段，鉴权缓存版本升为 29，避免旧缓存遗漏新字段。
- 流式及普通 OpenAI 过载处理优先遵循官方显式模型规则，无显式规则时保留定制五分钟冷却。
- Claude 桥接保留定制 fallback/thinking 顺序，并接入官方新模型支持。Wire 重新生成。

## 数据库兼容

312 份历史迁移 SQL 与安全快照逐字节一致。迁移按完整文件名和 checksum 识别，数字前缀重复不构成文件身份冲突。新增官方迁移如下：

1. `249_add_usage_logs_api_key_cost_index_notx.sql`
2. `250_openai_cache_write_ttl.sql`
3. `251_group_force_openai_ultrafast.sql`
4. `251_group_usage_rollup_nonblocking_build.sql`
5. `252_channel_pricing_ultrafast_multiplier.sql`

隔离 PostgreSQL 16 升级测试从快照结构起步，验证原迁移 checksum、17.25 用户余额、定制表字段保持，准确应用 5 份新迁移，重复执行幂等。未连接生产数据库。

## 验证

| 检查 | 结果 |
| --- | --- |
| 全量后端 `go test -tags=unit -json ./...` | 31,587 passed，46 skipped，0 failed；60 个包通过，51 个包无测试/跳过；exit 0 |
| 全仓储 PostgreSQL 16 / Redis 集成 | 1712 passed，2 skipped，exit 0 |
| 返利、体验金、批量图片资金安全真实 PG 用例 | 通过，包含批量结算奖励、过期与幂等新用例 |
| 快照结构升级、附加分组鉴权投影 | 真实 PG 验证通过 |
| 前端关键套件 | 620 passed / 31 files |
| GPT-6.2 默认导入及相邻组件定向套件 | 85 passed；CC Switch/白名单另 65 passed（与关键套件有重叠，不相加） |
| 前端 ESLint / vue-tsc / i18n / 生产构建 | 通过；构建仍有大 chunk 体积提示 |
| OpenAI / API compatibility / Claude / migrations 核心包 | 通过 |
| Wire / 嵌入前端的 backend build | 通过，macOS 本地产物 `/tmp/sub2-upstream-server` |
| 仓储最后清理定向测试 | 通过 |
| 冲突与差异检查 | 无未解决冲突及源码冲突标记；见下述上游空行说明 |

首次全量后端检查发现三组官方流式过载规则测试失败；统一过载错误处理入口后，官方规则及定制默认冷却的定向测试均通过。最终全量结果以表格为准。

全仓储集成使用临时 Go overlay，仅将 TestMain 的 Docker 服务启动替换为隔离 loopback PG/Redis fixture；原有测试主体、仓储及迁移不变。测试端口为 55462 / 56462，未使用应用数据库。升级测试须提供 `UPSTREAM_SYNC_UPGRADE_TEST_DSN` 与 `UPSTREAM_SYNC_BASELINE_DIR`，只接受指定 localhost 测试库；未提供时按设计 skip。

原始执行日志位于本机 `/tmp/sub2-upstream-*`，可能被系统清理。本报告保留结果与限制，不依赖临时日志长期存在。

标准 `git diff --cached --check` 仅报告官方 `250_openai_cache_write_ttl.sql:25` 原带末尾空行。该文件与官方逐字节一致，为保持迁移 checksum 不改；使用 `git -c core.whitespace=-blank-at-eof diff --cached --check` 检查其他空白错误通过。未修改仓库 Git whitespace 配置。

## 落地清单

- 环境变量 / 配置变更：应用无需新增配置；缓存版本更新由代码处理。
- 迁移 / 初始化：未来部署启动时由现有迁移器执行上述 5 份迁移；本次仅在隔离库执行。部署前备份生产数据库。
- 启动 / 重启：生产需另外部署本分支构建产物并重启，线上目前未更新。
- 运行中进程：本次临时 PG / Redis 已正常停止；无本任务遗留运行进程，未启动应用服务。
- 验收动作：部署后打开账号新增/导入页，确认默认白名单两个 GPT-6.2 均已选择；导入后确认账号模型设置保留它们。真实请求验证需使用有权限账号，未在本次执行。
- 已知限制：旧白名单不自动迁移；真实权限、线上运行、Linux 生产构建与生产升级未验证；本地组件和后端 harness 不能证明真实账号可用。
- 结论：本地合并交付完成后，仍需要部署、重启及实际账号验收方可在线使用。
