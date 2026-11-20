# 演练旧版 OmniFlow 数据库升级到 MoMo

在 **OmniFlow-API** 仓库根目录运行。需要 Bash、Git、Go 1.24 或更新版本和可用的 Docker；首次运行可能下载 Go 的 PostgreSQL 驱动和 `postgres:18.1-alpine3.23` 镜像。Git 仓库须包含候选提交及下面的两个基线提交。

```sh
bash docs/verification/momo-migration-upgrade/verify.sh
```

脚本默认用 `HEAD` 作为升级目标，忽略未提交的改动。可以指定其他已提交版本，或固定到首个交付候选：

```sh
bash docs/verification/momo-migration-upgrade/verify.sh 2216f9b66 91804e660 c412a4846
```

参数依次是候选版本、已有桌面应用分类的旧版、未引入桌面应用分类的旧版。替换候选提交即可复验后续分支；只有在 `migrations_runner.go`、`backend/migrations/` 下的嵌入文件和数据库驱动均未改变时，才直接沿用迁移器的演练结论。

每轮从指定 Git 提交构建生产迁移器 `repository.ApplyMigrations`，为两个基线分别创建库、写入合成数据，再各自升级并重新运行迁移器。两个库都建在同一个新建 PostgreSQL 容器中；容器无外部网络、不发布端口、没有本机数据目录挂载，也不读取应用的数据库连接配置。退出时移除该容器及其数据库卷。日志、迁移账本及业务摘要保留在命令最后打印的 `Evidence:` 目录。

对 `2216f9b66` 的两条路径均输出 `PASS`。在 `3a4f463fd` 上复跑了同一演练，结果一致。最终业务提交 `997e064eb` 与该次复验的迁移器、迁移 SQL 和数据库驱动依赖相同。

| 升级基线 | 保留历史迁移 | 新增 | 升级后 |
| --- | ---: | ---: | ---: |
| `91804e660`，已有 Aino 分类 | 323 | 9 | 332 |
| `c412a4846`，尚无桌面应用分类 | 322 | 10 | 332 |

- 已有迁移的 SQL 文件不变，账本的校验和与 `applied_at` 不变；重启迁移器后账本完全一致。`264_desktop_app_classification.sql` 和 `264_momo_workspaces.sql` 按完整文件名分别入账。
- 16 张业务表的行数和内容摘要一致，包括账号余额、认证、密钥、订阅、支付、用量和个人与团队资金。较旧基线新增的 `desktop_app` 独立校验：归档及哈希形式的旧 Aino key 正确保留或回填分类。
- 既有账号和已完成订单不会获得 MoMo 托管权益。新发的 MoMo key 独立归类；停用账号会禁用该 key，并排队停止它的工作区。

演练验证合成旧库的升级兼容性。生产上线前需按真实数据规模另行评估锁等待和索引构建窗口，尤其是 `269_momo_model_budget.sql` 在已有 `personal_funding_reservations` 表上添加的普通索引。
